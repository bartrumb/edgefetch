package hubstore

import (
	"bytes"
	"cmp"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/artifactpage"
	"github.com/bartrumb/edgefetch/v2/internal/crawljob"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/hostgaps"
	"github.com/bartrumb/edgefetch/v2/internal/hubevent"
	"github.com/bartrumb/edgefetch/v2/internal/tenant"
)

type blobMeta struct {
	Namespace, BlobSHA, ContentSHA string
	ContentBytes, StoredBytes      int
	CreatedAt                      int64
}

type markdownArtifactRecord struct {
	ID, OwnerID, URL, Title, Namespace, BlobSHA, ContentSHA string
	IsPrivate                                               bool
	Raw                                                     bool `json:"raw,omitempty"`
	Binary                                                  bool `json:"binary,omitempty"`
	TotalChars                                              int
	Checkpoints                                             []int
	SliceCheckpoints                                        []extract.MarkdownSliceCheckpoint
	CreatedAt                                               int64
}

type scrapeCacheEntry struct {
	ETag       string
	StoredAtMs int64
	Payload    map[string]any
}

type hostTelemetryRecord struct {
	Host, LastOutcome, WAFVendor, ContentState, AdapterID string
	OKCount, BlockedCount, ChallengeCount, ErrorCount     int
	LastStatus                                            int
	TotalLatencyMs, LastLatencyMs, UpdatedAt              int64
}

type jobRecord struct {
	Kind, ID, OwnerID string
	Data              map[string]any
	UpdatedAt         int64
}

type persistedStoreState struct {
	Blobs       map[string]blobMeta
	Artifacts   map[string]*markdownArtifactRecord
	ScrapeCache map[string]*scrapeCacheEntry
	Photos      map[string]*photoCacheEntry
	Hosts       map[string]*hostTelemetryRecord
	Jobs        map[string]*jobRecord
	Settings    map[string]string
	Events      []map[string]any
}

type memBlobEntry struct {
	key string
	gen uint64
}

// Store manages persistent disk-backed or bounded in-memory Hub state and gzipped artifacts.
type Store struct {
	mu                       sync.RWMutex
	dataDir, statePath       string
	maxMemBytes, curMemBytes int
	maxMemArtifacts          int
	memGenSeq                uint64
	memGen                   map[string]uint64
	memRing                  []memBlobEntry
	memBlobs                 map[string][]byte
	state                    persistedStoreState

	setsMu     sync.RWMutex
	setPruned  time.Time
	maxSetDisk int64

	versionsMu    sync.Mutex
	versions      map[string]string // without a data directory
	photoBlobPuts int64
}

func evictOldestEntry[V any](m map[string]V, capLimit int, tsOf func(V) int64) {
	for len(m) >= capLimit {
		oldestK, oldestT := "", int64(1<<63-1)
		for k, v := range m {
			if t := tsOf(v); t < oldestT {
				oldestT, oldestK = t, k
			}
		}
		if oldestK == "" {
			break
		}
		delete(m, oldestK)
	}
}

func canAccessTenant(ownerID, callerID string, callerIsOwner bool) bool {
	c := strings.TrimSpace(callerID)
	return callerIsOwner || (c != "" && ownerID == c)
}

// NewStore initializes a Hub store rooted at dataDir (or pure in-memory when dataDir == "").
func NewStore(dataDir string, maxMemBytes int) (*Store, error) {
	if maxMemBytes <= 0 {
		maxMemBytes = DefaultMaxMemBytes
	}
	s := &Store{
		maxMemBytes: maxMemBytes,
		memGen:      make(map[string]uint64),
		memBlobs:    make(map[string][]byte),
	}
	if trimmed := strings.TrimSpace(dataDir); trimmed != "" {
		clean := filepath.Clean(trimmed)
		if err := errors.Join(
			os.MkdirAll(filepath.Join(clean, "artifacts"), 0o700),
			os.MkdirAll(filepath.Join(clean, "state"), 0o700),
		); err != nil {
			return nil, fmt.Errorf("hubstore: create dirs: %w", err)
		}
		s.dataDir, s.statePath = clean, filepath.Join(clean, "state", "hub_state.json")
		raw, err := os.ReadFile(s.statePath)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("hubstore: read state: %w", err)
		}
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &s.state); err != nil {
				return nil, fmt.Errorf("hubstore: unmarshal state: %w", err)
			}
		}
	}
	s.state.Blobs, s.state.Artifacts = nonNilMap(s.state.Blobs), nonNilMap(s.state.Artifacts)
	s.state.ScrapeCache, s.state.Photos = nonNilMap(s.state.ScrapeCache), nonNilMap(s.state.Photos)
	s.state.Hosts = nonNilMap(s.state.Hosts)
	s.state.Jobs, s.state.Settings = nonNilMap(s.state.Jobs), nonNilMap(s.state.Settings)
	if s.SetsEnabled() {
		s.pruneSets(time.Now())
	}
	return s, nil
}

// DataDir returns the configured persistent root directory, or "" in memory-only mode.
func (s *Store) DataDir() string { return s.dataDir }

func (s *Store) saveStateLocked() error {
	if s.dataDir == "" {
		return nil
	}
	raw, err := json.Marshal(s.state)
	if err != nil {
		return err
	}
	return atomicWriteFile(s.statePath, raw)
}

// blobNamespaceDir percent-encodes colons so private namespaces (e.g. "raw_priv:owner") are valid
// directory names on Windows NTFS as well as POSIX filesystems. Because sanitizeIdentifier only emits
// [a-zA-Z0-9._:-] (never '%'), mapping ':' -> "%3A" is injective and collision-free.
func blobNamespaceDir(ns string) string {
	return strings.ReplaceAll(ns, ":", "%3A")
}

// PutGzipBlob verifies compressed + uncompressed SHA-256 digests and stores gzBytes under namespace.
func (s *Store) PutGzipBlob(namespace, blobSHA, contentSHA string, gzBytes []byte) error {
	ns, cleanBlob, cleanContent := sanitizeIdentifier(namespace, "default", 64), strings.ToLower(strings.TrimSpace(blobSHA)), strings.ToLower(strings.TrimSpace(contentSHA))
	if !isValidSHA256Hex(cleanBlob) || (cleanContent != "" && !isValidSHA256Hex(cleanContent)) {
		return ErrInvalidSHA256
	}
	if len(gzBytes) == 0 || len(gzBytes) > MaxArtifactStoredBytes {
		return ErrBlobTooLarge
	}
	if sha256Hex(gzBytes) != cleanBlob {
		return ErrBlobDigestMismatch
	}
	decoded, err := gunzipCapped(gzBytes, MaxArtifactContentBytes)
	if err != nil {
		return err
	}
	actualContent := sha256Hex(decoded)
	if cleanContent != "" && actualContent != cleanContent {
		return ErrContentHashMismatch
	}
	key := ns + "\x00" + cleanBlob
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dataDir != "" {
		if err := atomicWriteFile(filepath.Join(s.dataDir, "artifacts", blobNamespaceDir(ns), cleanBlob[:2], cleanBlob+".gz"), gzBytes); err != nil {
			return err
		}
	} else {
		if len(gzBytes) > s.maxMemBytes {
			return ErrBlobTooLarge
		}
		if prev, exists := s.memBlobs[key]; exists {
			s.curMemBytes -= len(prev)
			delete(s.memBlobs, key)
			delete(s.memGen, key)
		}
		for s.curMemBytes+len(gzBytes) > s.maxMemBytes && len(s.memRing) > 0 {
			oldest := s.memRing[0]
			s.memRing[0] = memBlobEntry{}
			s.memRing = s.memRing[1:]
			if curGen, ok := s.memGen[oldest.key]; !ok || curGen != oldest.gen {
				continue
			}
			s.curMemBytes -= len(s.memBlobs[oldest.key])
			delete(s.memBlobs, oldest.key)
			delete(s.memGen, oldest.key)
			delete(s.state.Blobs, oldest.key)
		}
		s.memGenSeq++
		gen := s.memGenSeq
		cp := bytes.Clone(gzBytes)
		s.memBlobs[key] = cp
		s.memGen[key] = gen
		s.memRing = append(s.memRing, memBlobEntry{key: key, gen: gen})
		s.curMemBytes += len(cp)
		if len(s.memRing) > max(len(s.memBlobs)*2, 64) || cap(s.memRing) > max(len(s.memBlobs)*4, 256) {
			compacted := make([]memBlobEntry, 0, len(s.memBlobs))
			for _, e := range s.memRing {
				if curGen, ok := s.memGen[e.key]; ok && curGen == e.gen {
					compacted = append(compacted, e)
				}
			}
			s.memRing = compacted
		}
	}
	s.state.Blobs[key] = blobMeta{ns, cleanBlob, actualContent, len(decoded), len(gzBytes), time.Now().UnixMilli()}
	return s.saveStateLocked()
}

// PutRawBlob compresses raw with gzip and persists the verified blob.
func (s *Store) PutRawBlob(namespace string, raw []byte) (blobSHA, contentSHA string, contentBytes, storedBytes int, err error) {
	if len(raw) > MaxArtifactContentBytes {
		return "", "", 0, 0, ErrBlobTooLarge
	}
	gzBytes, err := gzipCompressBytes(raw)
	if err != nil {
		return "", "", 0, 0, err
	}
	blobSHA, contentSHA = sha256Hex(gzBytes), sha256Hex(raw)
	if err := s.PutGzipBlob(namespace, blobSHA, contentSHA, gzBytes); err != nil {
		return "", "", 0, 0, err
	}
	return blobSHA, contentSHA, len(raw), len(gzBytes), nil
}

// GetGzipBlob retrieves and hash-verifies a stored gzip blob.
func (s *Store) GetGzipBlob(namespace, blobSHA string) ([]byte, bool, error) {
	ns, cleanBlob := sanitizeIdentifier(namespace, "default", 64), strings.ToLower(strings.TrimSpace(blobSHA))
	if !isValidSHA256Hex(cleanBlob) {
		return nil, false, ErrInvalidSHA256
	}
	if s.dataDir == "" {
		s.mu.RLock()
		b, ok := s.memBlobs[ns+"\x00"+cleanBlob]
		cp := bytes.Clone(b)
		s.mu.RUnlock()
		return cp, ok, nil
	}
	b, err := os.ReadFile(filepath.Join(s.dataDir, "artifacts", blobNamespaceDir(ns), cleanBlob[:2], cleanBlob+".gz"))
	if errors.Is(err, os.ErrNotExist) && strings.Contains(ns, ":") {
		// Backward-compatibility read fallback for legacy POSIX stores created before colon escaping.
		// Ignore fallback errors (e.g. ERROR_INVALID_NAME on Windows NTFS) so missing blobs still return (nil, false, nil).
		if legacy, lErr := os.ReadFile(filepath.Join(s.dataDir, "artifacts", ns, cleanBlob[:2], cleanBlob+".gz")); lErr == nil {
			b, err = legacy, nil
		}
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if sha256Hex(b) != cleanBlob {
		return nil, false, ErrBlobDigestMismatch
	}
	return b, true, nil
}

// GetDecodedBlob retrieves, gunzips (capped at maxBytes), and verifies a stored blob.
func (s *Store) GetDecodedBlob(namespace, blobSHA string, maxBytes int) ([]byte, bool, error) {
	gzBytes, ok, err := s.GetGzipBlob(namespace, blobSHA)
	if !ok || err != nil {
		return nil, ok, err
	}
	decoded, err := gunzipCapped(gzBytes, maxBytes)
	if err != nil {
		return nil, false, err
	}
	s.mu.RLock()
	meta, hasMeta := s.state.Blobs[sanitizeIdentifier(namespace, "default", 64)+"\x00"+strings.ToLower(strings.TrimSpace(blobSHA))]
	s.mu.RUnlock()
	if hasMeta && meta.ContentSHA != "" && sha256Hex(decoded) != meta.ContentSHA {
		return nil, false, ErrContentHashMismatch
	}
	return decoded, true, nil
}

func (s *Store) evictMemArtifactsLocked(incomingID string) {
	if s.dataDir != "" {
		return
	}
	if _, exists := s.state.Artifacts[incomingID]; exists {
		return
	}
	limit := s.maxMemArtifacts
	if limit <= 0 {
		limit = MaxMemArtifactRecords
	}
	if len(s.state.Artifacts) < limit {
		return
	}
	for id, rec := range s.state.Artifacts {
		if _, ok := s.memBlobs[rec.Namespace+"\x00"+rec.BlobSHA]; !ok {
			delete(s.state.Artifacts, id)
		}
	}
	evictOldestEntry(s.state.Artifacts, limit, func(v *markdownArtifactRecord) int64 { return v.CreatedAt })
}

// PersistMarkdownArtifact sanitizes and stores a derived Markdown document + slice checkpoints.
func (s *Store) PersistMarkdownArtifact(ownerID, urlStr, title, markdown string, isPrivate bool) (artifactID string, totalChars int, checkpoints []int, err error) {
	cleanOwner, ownerNS := strings.TrimSpace(ownerID), "pub"
	if isPrivate {
		ownerNS = "priv:" + hashedUserNamespace(cleanOwner)
	}
	artifactID, cleanMD := sha256Hex([]byte(ownerNS+"\x00"+urlStr+"\x00"+markdown)), extract.SanitizeFullMarkdownDocumentForArtifact(markdown)
	sliceCps := extract.ComputeMarkdownSliceCheckpoints(cleanMD, 0)
	checkpoints = make([]int, len(sliceCps))
	for i, cp := range sliceCps {
		checkpoints[i] = cp.Pos
	}
	blobNS := sanitizeIdentifier("md_"+ownerNS, "md_pub", 64)
	blobSHA, contentSHA, _, _, err := s.PutRawBlob(blobNS, []byte(cleanMD))
	if err != nil {
		return "", 0, nil, err
	}
	s.mu.Lock()
	s.evictMemArtifactsLocked(artifactID)
	s.state.Artifacts[artifactID] = &markdownArtifactRecord{
		ID: artifactID, OwnerID: cleanOwner, URL: urlStr, Title: extract.SanitizeScrapedMeta(title),
		Namespace: blobNS, BlobSHA: blobSHA, ContentSHA: contentSHA, IsPrivate: isPrivate,
		TotalChars: len(cleanMD), Checkpoints: checkpoints, SliceCheckpoints: sliceCps, CreatedAt: time.Now().UnixMilli(),
	}
	err = s.saveStateLocked()
	s.mu.Unlock()
	if err != nil {
		return "", 0, nil, err
	}
	return artifactID, len(cleanMD), slices.Clone(checkpoints), nil
}

// PersistRawArtifact stores raw UTF-8 text (e.g. truncated HTML or JSON) verbatim without Markdown sanitization.
func (s *Store) PersistRawArtifact(ownerID, urlStr, title, raw string, isPrivate bool) (artifactID string, totalChars int, err error) {
	cleanOwner, ownerNS := strings.TrimSpace(ownerID), "pub"
	if isPrivate {
		ownerNS = "priv:" + hashedUserNamespace(cleanOwner)
	}
	artifactID = sha256Hex([]byte("raw\x00" + ownerNS + "\x00" + urlStr + "\x00" + raw))
	blobNS := sanitizeIdentifier("raw_"+ownerNS, "raw_pub", 64)
	blobSHA, contentSHA, _, _, err := s.PutRawBlob(blobNS, []byte(raw))
	if err != nil {
		return "", 0, err
	}
	s.mu.Lock()
	s.evictMemArtifactsLocked(artifactID)
	s.state.Artifacts[artifactID] = &markdownArtifactRecord{
		ID: artifactID, OwnerID: cleanOwner, URL: urlStr, Title: extract.SanitizeScrapedMeta(title),
		Namespace: blobNS, BlobSHA: blobSHA, ContentSHA: contentSHA, IsPrivate: isPrivate, Raw: true,
		TotalChars: len(raw), CreatedAt: time.Now().UnixMilli(),
	}
	err = s.saveStateLocked()
	s.mu.Unlock()
	if err != nil {
		return "", 0, err
	}
	return artifactID, len(raw), nil
}

// ArtifactText is one stored artifact's text, opened for a caller who may read it. Offsets are bytes.
type ArtifactText struct {
	ID, URL, Title string
	Text           string
	Raw            bool
	Binary         bool
	TotalBytes     int
	checkpoints    []extract.MarkdownSliceCheckpoint
}

// Slice returns Text[start:end], verbatim for raw artifacts or through the fence-safe Markdown sanitizer otherwise.
func (a *ArtifactText) Slice(start, end int) string {
	if start >= end {
		return ""
	}
	if a.Raw {
		return a.Text[start:end]
	}
	if len(a.checkpoints) == 0 && len(a.Text) > 16384 {
		a.checkpoints = extract.ComputeMarkdownSliceCheckpoints(a.Text, 0)
	}
	return extract.SanitizeMarkdownPageSlice(a.Text, start, a.Text[start:end], false, a.checkpoints)
}

// OpenArtifactText resolves an artifact ID for one caller. Missing artifacts and another tenant's private ones are the
// same 404. It is the only access check, so paging and searching an artifact cannot differ.
func (s *Store) OpenArtifactText(callerOwnerID string, callerIsOwner bool, artifactID string) (art *ArtifactText, status int, errCode string) {
	_, cleanID, ok := artifactpage.ReadID(artifactID)
	if !ok {
		return nil, artifactpage.InvalidID.Status, artifactpage.InvalidID.Code
	}
	s.mu.RLock()
	rec, ok := s.state.Artifacts[cleanID]
	s.mu.RUnlock()
	if !ok || (rec.IsPrivate && !canAccessTenant(rec.OwnerID, callerOwnerID, callerIsOwner)) {
		return nil, 404, "not_found"
	}
	rawBytes, found, err := s.GetDecodedBlob(rec.Namespace, rec.BlobSHA, MaxArtifactContentBytes)
	if !found || err != nil {
		return nil, 404, "not_found"
	}
	isBinary := rec.Binary || (rec.Raw && !utf8.Valid(rawBytes))
	text := string(rawBytes)
	if isBinary {
		text = base64.StdEncoding.EncodeToString(rawBytes)
	}
	return &ArtifactText{
		ID:          cleanID,
		URL:         rec.URL,
		Title:       rec.Title,
		Text:        text,
		Raw:         rec.Raw,
		Binary:      isBinary,
		TotalBytes:  len(rawBytes),
		checkpoints: rec.SliceCheckpoints,
	}, 200, ""
}

// ReadArtifactPage returns a slice page enforcing private tenant isolation (verbatim for raw artifacts, fence-safe for Markdown).
func (s *Store) ReadArtifactPage(callerOwnerID string, callerIsOwner bool, artifactID string, offset, maxChars int) (page map[string]any, status int, errCode string) {
	return s.ReadArtifactPageWithFormat(callerOwnerID, callerIsOwner, artifactID, "", offset, maxChars)
}

// ReadArtifactPageWithFormat returns a slice page enforcing private tenant isolation. Passing requestedFormat="raw"
// on a Markdown artifact returns exact verbatim characters without synthetic code-fence closing/reopening.
func (s *Store) ReadArtifactPageWithFormat(callerOwnerID string, callerIsOwner bool, artifactID, requestedFormat string, offset, maxChars int) (page map[string]any, status int, errCode string) {
	art, status, errCode := s.OpenArtifactText(callerOwnerID, callerIsOwner, artifactID)
	if art == nil {
		return nil, status, errCode
	}
	maxChars = artifactpage.Limit(maxChars)
	total := len(art.Text)
	cut := artifactpage.Cut(total, offset, maxChars, func(i int) bool { return !utf8.RuneStart(art.Text[i]) })
	rawSlice := art.Text[cut.Start:cut.End]
	wantsRaw := art.Raw || strings.EqualFold(strings.TrimSpace(requestedFormat), "raw")
	sliceText := rawSlice
	syntheticFences := false
	format := "raw"
	if !wantsRaw {
		format = "markdown"
		sliceText = art.Slice(cut.Start, cut.End)
		syntheticFences = extract.HasSyntheticFences(rawSlice, sliceText)
	}
	var nextOffset any
	if cut.Next != nil {
		nextOffset = *cut.Next
	}
	out := map[string]any{"ok": true, "id": art.ID, "artifactId": art.ID, "url": art.URL, "title": art.Title, "format": format}
	out["offset"], out["maxChars"], out["totalChars"] = cut.Start, maxChars, total
	if offset > total || offset < 0 {
		out["offsetClamped"] = true
		out["requestedOffset"] = offset
	}
	out["content"], out["nextOffset"], out["hasMore"] = sliceText, nextOffset, cut.Next != nil
	if art.Binary {
		out["bodyEncoding"] = "base64"
		out["totalBytes"] = art.TotalBytes
	} else if format != "raw" {
		out["markdown"] = sliceText
	}
	if syntheticFences {
		out["syntheticFences"] = true
	}
	return out, 200, ""
}

func etagMatches(ifNoneMatch, targetETag string) bool {
	trimmed, bareTarget := strings.TrimSpace(ifNoneMatch), strings.Trim(targetETag, `"`)
	if trimmed == "" || targetETag == "" {
		return false
	}
	if trimmed == "*" {
		return true
	}
	for _, part := range strings.Split(trimmed, ",") {
		cand := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(part), "W/"), "w/"))
		if cand == targetETag || strings.Trim(cand, `"`) == bareTarget {
			return true
		}
	}
	return false
}

// PutScrapeCache stores a scrape response payload and returns its strong HTTP ETag.
func (s *Store) PutScrapeCache(cacheKey string, payload map[string]any) (etag string) {
	if strings.TrimSpace(cacheKey) == "" {
		return ""
	}
	cloned := cloneMap(payload)
	rawJSON, _ := json.Marshal(cloned)
	etag = fmt.Sprintf(`"ef-%s"`, sha256Hex(rawJSON)[:32])
	s.mu.Lock()
	if _, exists := s.state.ScrapeCache[cacheKey]; !exists {
		evictOldestEntry(s.state.ScrapeCache, MaxScrapeCacheEntries, func(v *scrapeCacheEntry) int64 { return v.StoredAtMs })
	}
	s.state.ScrapeCache[cacheKey] = &scrapeCacheEntry{etag, time.Now().UnixMilli(), cloned}
	_ = s.saveStateLocked()
	s.mu.Unlock()
	return etag
}

// GetScrapeCache looks up a cached scrape response honoring maxAgeMs and If-None-Match (304).
func (s *Store) GetScrapeCache(cacheKey string, maxAgeMs int64, ifNoneMatch string) (payload map[string]any, etag string, notModified bool, hit bool) {
	if cacheKey == "" || maxAgeMs <= 0 {
		return nil, "", false, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	entry, ok := s.state.ScrapeCache[cacheKey]
	if !ok || max(int64(0), time.Now().UnixMilli()-entry.StoredAtMs) > maxAgeMs {
		return nil, "", false, false
	}
	if etagMatches(ifNoneMatch, entry.ETag) {
		return nil, entry.ETag, true, true
	}
	return cloneMap(entry.Payload), entry.ETag, false, true
}

// RecordHostTelemetry records per-host outcome, WAF classification, adapter hit, and latency.
func (s *Store) RecordHostTelemetry(host, outcome string, status int, wafVendor, contentState, adapterID string, latencyMs int64) {
	clean := strings.ToLower(strings.TrimSpace(host))
	if h, _, err := net.SplitHostPort(clean); err == nil {
		clean = h
	}
	if clean = strings.TrimRight(clean, "."); clean == "" {
		return
	}
	outNorm := strings.ToLower(strings.TrimSpace(outcome))
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.state.Hosts[clean]
	if !ok {
		evictOldestEntry(s.state.Hosts, MaxTrackedHostRecords, func(v *hostTelemetryRecord) int64 { return v.UpdatedAt })
		rec = &hostTelemetryRecord{Host: clean}
		s.state.Hosts[clean] = rec
	}
	switch outNorm {
	case "ok", "success":
		rec.OKCount++
	case "blocked", "waf_blocked", "forbidden":
		rec.BlockedCount++
	case "challenge", "captcha", "turnstile", "waf_challenge":
		rec.ChallengeCount++
	default:
		if outNorm == "" && status >= 200 && status < 400 {
			rec.OKCount, outNorm = rec.OKCount+1, "ok"
		} else {
			rec.ErrorCount, outNorm = rec.ErrorCount+1, cmp.Or(outNorm, "error")
		}
	}
	rec.LastStatus, rec.LastOutcome, rec.UpdatedAt = status, outNorm, time.Now().UnixMilli()
	rec.WAFVendor = cmp.Or(wafVendor, rec.WAFVendor)
	rec.ContentState = cmp.Or(contentState, rec.ContentState)
	rec.AdapterID = cmp.Or(adapterID, rec.AdapterID)
	if latencyMs > 0 {
		rec.TotalLatencyMs, rec.LastLatencyMs = rec.TotalLatencyMs+latencyMs, latencyMs
	}
	_ = s.saveStateLocked()
}

// ListHosts returns host telemetry sorted by total requests descending.
func (s *Store) ListHosts(limit int) []map[string]any {
	if limit <= 0 {
		limit = 100
	}
	limit = min(limit, 1000)
	s.mu.RLock()
	rows := make([]hostTelemetryRecord, 0, len(s.state.Hosts))
	for _, v := range s.state.Hosts {
		rows = append(rows, *v)
	}
	s.mu.RUnlock()
	slices.SortFunc(rows, func(a, b hostTelemetryRecord) int {
		return cmp.Or(cmp.Compare(b.requests(), a.requests()), cmp.Compare(b.UpdatedAt, a.UpdatedAt), strings.Compare(a.Host, b.Host))
	})
	rows = rows[:min(len(rows), limit)]
	out := make([]map[string]any, len(rows))
	for i, r := range rows {
		out[i] = r.row()
	}
	return out
}

func (r *hostTelemetryRecord) requests() int {
	return r.OKCount + r.BlockedCount + r.ChallengeCount + r.ErrorCount
}

func (r *hostTelemetryRecord) avgLatencyMs() int64 {
	if n := r.requests(); n > 0 {
		return r.TotalLatencyMs / int64(n)
	}
	return 0
}

func (r *hostTelemetryRecord) row() map[string]any {
	return map[string]any{
		"host": r.Host, "requests": r.requests(), "okCount": r.OKCount, "blockedCount": r.BlockedCount,
		"challengeCount": r.ChallengeCount, "errorCount": r.ErrorCount, "wafVendor": r.WAFVendor, "contentState": r.ContentState,
		"updatedAt": r.UpdatedAt, "lastStatus": r.LastStatus, "lastOutcome": r.LastOutcome, "adapterId": r.AdapterID,
		"avgLatencyMs": r.avgLatencyMs(),
	}
}

// HostGaps returns what is known about the hosts requested since sinceMs, for hostgaps.List. This hub counts requests
// per host and not which of them needed a browser.
func (s *Store) HostGaps(sinceMs int64) []hostgaps.Host {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []hostgaps.Host
	for _, r := range s.state.Hosts {
		if r.UpdatedAt >= sinceMs {
			out = append(out, hostgaps.Host{
				Host: r.Host, TotalFetches: float64(r.requests()), NonOKCount: float64(r.requests() - r.OKCount),
				AvgDurationMs: float64(r.avgLatencyMs()), LastSeenAt: float64(r.UpdatedAt),
			})
		}
	}
	slices.SortFunc(out, func(a, b hostgaps.Host) int { return strings.Compare(a.Host, b.Host) })
	return out
}

// PutJob stores or updates an async job (`batch_scrape`, `crawl`, `agent`, `catalog`).
func (s *Store) PutJob(kind, id, ownerID string, data map[string]any) {
	if kind != "" && id != "" {
		s.mu.Lock()
		key := kind + "\x00" + id
		if existing, ok := s.state.Jobs[key]; ok && existing.Data != nil && existing.Data["status"] == "cancelled" && data["status"] != "cancelled" {
			s.mu.Unlock()
			return
		}
		s.state.Jobs[key] = &jobRecord{kind, id, strings.TrimSpace(ownerID), cloneMap(data), time.Now().UnixMilli()}
		s.dropOldJobsLocked(time.Now())
		_ = s.saveStateLocked()
		s.mu.Unlock()
	}
}

// dropOldJobsLocked removes jobs above the limits. Job records hold whole pages and are written together, so they must
// not pile up.
func (s *Store) dropOldJobsLocked(now time.Time) {
	kept := make([]crawljob.KeptJob, 0, len(s.state.Jobs))
	for key, rec := range s.state.Jobs {
		kept = append(kept, crawljob.KeptJob{ID: key, User: rec.OwnerID, At: rec.UpdatedAt})
	}
	for _, key := range crawljob.JobsToDrop(kept, now.UnixMilli()) {
		delete(s.state.Jobs, key)
	}
}

// GetJob returns a job to the user who started it, and to nobody else.
func (s *Store) GetJob(kind, id, callerOwnerID string) (map[string]any, bool) {
	s.mu.RLock()
	rec, ok := s.state.Jobs[kind+"\x00"+id]
	var out map[string]any
	if ok && tenant.MayReadRun(rec.OwnerID, "private", &callerOwnerID) {
		out = cloneMap(rec.Data)
	} else {
		ok = false
	}
	s.mu.RUnlock()
	return out, ok
}

// DeleteOrCancelJob marks an authorized async job as cancelled (`"status": "cancelled"`, `"cancelled": true`).
func (s *Store) DeleteOrCancelJob(kind, id, callerOwnerID string) (map[string]any, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.state.Jobs[kind+"\x00"+id]
	if !ok || !tenant.MayReadRun(rec.OwnerID, "private", &callerOwnerID) {
		return nil, false
	}
	rec.Data = nonNilMap(rec.Data)
	switch rec.Data["status"] {
	case "completed", "failed": // a finished job keeps its result
		return cloneMap(rec.Data), true
	}
	rec.Data["status"], rec.Data["cancelled"], rec.UpdatedAt = "cancelled", true, time.Now().UnixMilli()
	if payload, ok := rec.Data["payload"].(map[string]any); ok {
		payload["status"] = "cancelled"
	}
	_ = s.saveStateLocked()
	return cloneMap(rec.Data), true
}

// GetSetting returns a Hub setting value by key.
func (s *Store) GetSetting(key string) (string, bool) {
	s.mu.RLock()
	v, ok := s.state.Settings[key]
	s.mu.RUnlock()
	return v, ok
}

// SetSetting updates and persists a Hub setting value.
func (s *Store) SetSetting(key, val string) {
	if strings.TrimSpace(key) != "" {
		s.mu.Lock()
		s.state.Settings[key] = val
		_ = s.saveStateLocked()
		s.mu.Unlock()
	}
}

// AppendEvents adds entries to the activity log, which keeps the newest of each level. Entries about fetches reach the
// disk with the next other change: the whole state is one file, and there is one such entry for every page.
func (s *Store) AppendEvents(events ...hubevent.Event) {
	now := time.Now().UnixMilli()
	s.mu.Lock()
	defer s.mu.Unlock()
	save := false
	for _, ev := range events {
		ev = ev.Bounded()
		save = save || ev.Category != "crawl" || ev.Level != hubevent.Info
		s.state.Events = append(s.state.Events, map[string]any{
			"ts": now, "level": ev.Level, "category": ev.Category, "event": ev.Name, "summary": ev.Summary, "details": ev.Details,
		})
	}
	s.state.Events = newestEvents(s.state.Events)
	if save {
		_ = s.saveStateLocked()
	}
}

func newestEvents(events []map[string]any) []map[string]any {
	info, warnings := 0, 0
	first := len(events)
	kept := make([]map[string]any, len(events))
	for _, ev := range slices.Backward(events) {
		count, limit := &warnings, hubevent.MaxWarnings
		if ev["level"] == hubevent.Info {
			count, limit = &info, hubevent.MaxInfo
		}
		if *count < limit {
			*count++
			first--
			kept[first] = ev
		}
	}
	return kept[first:]
}

// ListPortalEvents returns up to maxWarn warn/error events and maxInfo info events (newest first), matching the
// Cloudflare hub's admin portal query so high-volume fetches cannot hide older warnings.
func (s *Store) ListPortalEvents(maxWarn, maxInfo int) []map[string]any {
	if maxWarn <= 0 {
		maxWarn = 75
	}
	if maxInfo <= 0 {
		maxInfo = 75
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]map[string]any, 0, min(maxWarn+maxInfo, len(s.state.Events)))
	warnings, info := 0, 0
	for _, ev := range slices.Backward(s.state.Events) {
		if ev["level"] == hubevent.Info {
			if info >= maxInfo {
				continue
			}
			info++
		} else {
			if warnings >= maxWarn {
				continue
			}
			warnings++
		}
		out = append(out, cloneMap(ev))
		if warnings >= maxWarn && info >= maxInfo {
			break
		}
	}
	return out
}

// ClearEvents removes all retained operational events.
func (s *Store) ClearEvents() {
	s.mu.Lock()
	s.state.Events = make([]map[string]any, 0)
	_ = s.saveStateLocked()
	s.mu.Unlock()
}
