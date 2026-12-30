package hubstore

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/artifactset"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
	"github.com/bartrumb/edgefetch/v2/internal/websearch"
)

func TestAskProviderStripsBasicAuthFromOTLPSpan(t *testing.T) {
	var otlpMu sync.Mutex
	var otlpPayloads []string
	otlpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		otlpMu.Lock()
		otlpPayloads = append(otlpPayloads, string(b))
		otlpMu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer otlpSrv.Close()

	var seenAuth string
	searxSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"results":[{"url":"https://example.com/a","title":"A","content":"ok"}]}`)
	}))
	defer searxSrv.Close()

	parsed, err := url.Parse(searxSrv.URL)
	if err != nil {
		t.Fatalf("parse searx URL: %v", err)
	}
	const (
		searxUser = "searx-basic-user"
		searxPass = "searx-basic-secret-pass"
	)
	parsed.User = url.UserPassword(searxUser, searxPass)
	authURL := parsed.String() + "/search?q=test&format=json"

	exp := otel.NewExporterFromEnv(func(k string) string {
		if k == "OTEL_EXPORTER_OTLP_ENDPOINT" {
			return otlpSrv.URL
		}
		return ""
	}, "edgefetch-hub-test", "2.9.0", nil)
	if exp == nil {
		t.Fatal("expected live OTLP exporter")
	}

	rootCtx := otel.WithTraceContext(context.Background(), otel.ExtractOrNew(nil))
	cfg := SearchConfig{OtelExporter: exp}

	out := cfg.askProvider(rootCtx, searxSrv.Client(), &websearch.ProviderCall{
		Provider:  "searxng",
		Method:    http.MethodGet,
		URL:       authURL,
		TimeoutMs: 5000,
	})
	if out.Status != http.StatusOK {
		t.Fatalf("askProvider status=%d failure=%q", out.Status, out.Failure)
	}
	wantAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte(searxUser+":"+searxPass))
	if seenAuth != wantAuth {
		t.Fatalf("Authorization header = %q, want %q", seenAuth, wantAuth)
	}

	// Malformed URL with embedded credentials must also never leak to OTLP.
	_ = cfg.askProvider(rootCtx, searxSrv.Client(), &websearch.ProviderCall{
		Provider:  "searxng",
		Method:    http.MethodGet,
		URL:       "http://bad-user:bad-secret@127.0.0.1:1/%zz",
		TimeoutMs: 1000,
	})

	_ = exp.Close()

	otlpMu.Lock()
	joined := strings.Join(otlpPayloads, "\n")
	otlpMu.Unlock()
	if !strings.Contains(joined, "edgefetch.search.searxng") {
		t.Fatalf("expected searxng span in OTLP export, got: %s", joined)
	}
	for _, secret := range []string{searxUser, searxPass, "bad-user", "bad-secret", searxUser + ":" + searxPass} {
		if strings.Contains(joined, secret) {
			t.Fatalf("OTLP payload leaked credential %q: %s", secret, joined)
		}
	}
}

func TestTenantNamespaceCollisionIsolation(t *testing.T) {
	// 1. Collection key isolation against colon spoofing, lossy sanitization, and prefix truncation.
	aliceKey, aliceDisp := ResolveCollectionKey("alice", false, "docs")
	ownerSpoofKey, ownerSpoofDisp := ResolveCollectionKey("owner", true, aliceKey)
	if ownerSpoofKey == aliceKey {
		t.Fatalf("owner collection key %q collided with member key %q", ownerSpoofKey, aliceKey)
	}
	if strings.Contains(ownerSpoofKey, ":") || strings.Contains(ownerSpoofDisp, ":") {
		t.Fatalf("owner collection key/display must not contain colon: key=%q disp=%q", ownerSpoofKey, ownerSpoofDisp)
	}
	if aliceDisp != "docs" {
		t.Fatalf("alice display collection = %q, want docs", aliceDisp)
	}

	uAB, _ := ResolveCollectionKey("a:b", false, "c")
	uA, _ := ResolveCollectionKey("a", false, "b:c")
	if uAB == uA {
		t.Fatalf("colon-split collection key collision: %q", uAB)
	}

	uPlus, _ := ResolveCollectionKey("alice+1", false, "docs")
	uSlash, _ := ResolveCollectionKey("alice/1", false, "docs")
	if uPlus == uSlash {
		t.Fatalf("lossy sanitizeIdentifier collision between alice+1 and alice/1: %q", uPlus)
	}

	prefix := strings.Repeat("a", 70)
	uLong1, _ := ResolveCollectionKey(prefix+"-one", false, "docs")
	uLong2, _ := ResolveCollectionKey(prefix+"-two", false, "docs")
	if uLong1 == uLong2 {
		t.Fatalf("prefix truncation collision for long user IDs: %q", uLong1)
	}

	idx, err := NewCollectionIndex("")
	if err != nil {
		t.Fatalf("NewCollectionIndex: %v", err)
	}
	idx.ReplacePageChunks(uPlus, "docs", "https://example.com/1", "Plus Doc", "uniquefirsttenanttoken")
	idx.ReplacePageChunks(uSlash, "docs", "https://example.com/1", "Slash Doc", "uniquesecondtenanttoken")
	if hits := idx.Search(uSlash, "uniquefirsttenanttoken", 5, ""); len(hits) != 0 {
		t.Fatalf("tenant leak from alice+1 to alice/1: %+v", hits)
	}
	if hits := idx.Search(uPlus, "uniquesecondtenanttoken", 5, ""); len(hits) != 0 {
		t.Fatalf("tenant leak from alice/1 to alice+1: %+v", hits)
	}

	// 2. Private Markdown and Raw artifacts for colliding-sanitized and long-prefix user IDs.
	s, err := NewStore(t.TempDir(), 0)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	mdID1, _, _, err := s.PersistMarkdownArtifact("alice+1", "https://example.com/doc", "Title", "# Shared Content", true)
	if err != nil {
		t.Fatalf("PersistMarkdownArtifact alice+1: %v", err)
	}
	mdID2, _, _, err := s.PersistMarkdownArtifact("alice/1", "https://example.com/doc", "Title", "# Shared Content", true)
	if err != nil {
		t.Fatalf("PersistMarkdownArtifact alice/1: %v", err)
	}
	if mdID1 == mdID2 {
		t.Fatalf("private Markdown artifact ID collision between alice+1 and alice/1: %q", mdID1)
	}
	if _, status, _ := s.OpenArtifactText("alice+1", false, mdID1); status != 200 {
		t.Fatalf("alice+1 cannot read own Markdown artifact: status=%d", status)
	}
	if _, status, _ := s.OpenArtifactText("alice/1", false, mdID1); status != 404 {
		t.Fatalf("alice/1 read alice+1 Markdown artifact: status=%d", status)
	}

	rawID1, _, err := s.PersistRawArtifact(prefix+"-one", "https://example.com/raw", "Raw", "same-raw-body", true)
	if err != nil {
		t.Fatalf("PersistRawArtifact long1: %v", err)
	}
	rawID2, _, err := s.PersistRawArtifact(prefix+"-two", "https://example.com/raw", "Raw", "same-raw-body", true)
	if err != nil {
		t.Fatalf("PersistRawArtifact long2: %v", err)
	}
	if rawID1 == rawID2 {
		t.Fatalf("private raw artifact ID collision for long-prefix users: %q", rawID1)
	}
	if _, status, _ := s.OpenArtifactText(prefix+"-one", false, rawID1); status != 200 {
		t.Fatalf("long user 1 cannot read own raw artifact: status=%d", status)
	}
	if _, status, _ := s.OpenArtifactText(prefix+"-two", false, rawID1); status != 404 {
		t.Fatalf("long user 2 read long user 1 raw artifact: status=%d", status)
	}
}

func TestAtomicWriteFileConcurrentReadersAndFailedReplacePreservesTarget(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "state.json")
	initial := []byte(`{"version":0,"payload":"` + strings.Repeat("a", 4096) + `"}`)
	if err := atomicWriteFile(target, initial); err != nil {
		t.Fatalf("initial atomicWriteFile: %v", err)
	}

	stop := make(chan struct{})
	var readerErr atomic.Value
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					raw, err := os.ReadFile(target)
					if err != nil {
						readerErr.CompareAndSwap(nil, fmt.Errorf("read failed: %w", err))
						return
					}
					var doc map[string]any
					if err := json.Unmarshal(raw, &doc); err != nil {
						readerErr.CompareAndSwap(nil, fmt.Errorf("corrupt json: %w", err))
						return
					}
				}
			}
		}()
	}

	for i := 1; i <= 40; i++ {
		body := fmt.Appendf(nil, `{"version":%d,"payload":"%s"}`, i, strings.Repeat("b", 4096))
		if err := atomicWriteFile(target, body); err != nil {
			close(stop)
			wg.Wait()
			t.Fatalf("atomicWriteFile %d: %v", i, err)
		}
	}
	close(stop)
	wg.Wait()
	if errVal := readerErr.Load(); errVal != nil {
		t.Fatalf("concurrent reader observed broken state: %v", errVal)
	}

	// Failed replace (target is an existing non-empty directory) must preserve target and clean up temp file.
	dirTarget := filepath.Join(dir, "cannot-replace-dir")
	if err := os.MkdirAll(dirTarget, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	sentinel := filepath.Join(dirTarget, "keep.txt")
	if err := os.WriteFile(sentinel, []byte("keep"), 0o600); err != nil {
		t.Fatalf("write sentinel: %v", err)
	}
	if err := atomicWriteFile(dirTarget, []byte("overwrite")); err == nil {
		t.Fatal("expected atomicWriteFile over non-empty directory to fail")
	}
	if got, err := os.ReadFile(sentinel); err != nil || string(got) != "keep" {
		t.Fatalf("target directory was damaged on failed replace: got=%q err=%v", string(got), err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	for _, ent := range entries {
		if strings.HasPrefix(ent.Name(), ".tmp-") {
			t.Fatalf("leftover temp file after failed atomicWriteFile: %s", ent.Name())
		}
	}
}

func TestMemStoreBlobReinsertGenerationAndArtifactCap(t *testing.T) {
	// Create payloads whose compressed size is ~80-110 bytes so 2 fit in 260 bytes and 3 trigger eviction.
	p1 := bytes.Repeat([]byte("alpha-1234567890-"), 20)
	p2 := bytes.Repeat([]byte("bravo-0987654321-"), 20)
	p3 := bytes.Repeat([]byte("charlie-abcdefgh-"), 20)

	gz1, err := gzipCompressBytes(p1)
	if err != nil {
		t.Fatal(err)
	}
	gz2, err := gzipCompressBytes(p2)
	if err != nil {
		t.Fatal(err)
	}
	gz3, err := gzipCompressBytes(p3)
	if err != nil {
		t.Fatal(err)
	}
	// Capacity fits any 2 of the 3 compressed blobs, not all 3.
	capBytes := len(gz1) + len(gz2) + 8
	if capBytes >= len(gz1)+len(gz2)+len(gz3) {
		t.Fatalf("unexpected compressed sizes: %d %d %d", len(gz1), len(gz2), len(gz3))
	}

	s, err := NewStore("", capBytes)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	sha1, _, _, _, err := s.PutRawBlob("ns", p1)
	if err != nil {
		t.Fatalf("PutRawBlob p1: %v", err)
	}
	sha2, _, _, _, err := s.PutRawBlob("ns", p2)
	if err != nil {
		t.Fatalf("PutRawBlob p2: %v", err)
	}
	// Re-insert p1 so p1 is newer than p2; stale ring entry for p1 must not evict p1 when p3 arrives.
	if _, _, _, _, err := s.PutRawBlob("ns", p1); err != nil {
		t.Fatalf("re-insert p1: %v", err)
	}
	sha3, _, _, _, err := s.PutRawBlob("ns", p3)
	if err != nil {
		t.Fatalf("PutRawBlob p3: %v", err)
	}

	if got, ok, err := s.GetDecodedBlob("ns", sha1, 4096); err != nil || !ok || !bytes.Equal(got, p1) {
		t.Fatalf("recently re-inserted blob p1 was prematurely evicted: ok=%v err=%v", ok, err)
	}
	if _, ok, _ := s.GetGzipBlob("ns", sha2); ok {
		t.Fatal("expected oldest untouched blob p2 to be evicted")
	}
	if got, ok, err := s.GetDecodedBlob("ns", sha3, 4096); err != nil || !ok || !bytes.Equal(got, p3) {
		t.Fatalf("newly inserted blob p3 missing: ok=%v err=%v", ok, err)
	}

	// Repeated re-inserts of the same key must compact memRing rather than growing unboundedly.
	for range 200 {
		if _, _, _, _, err := s.PutRawBlob("ns", p1); err != nil {
			t.Fatalf("repeat put p1: %v", err)
		}
	}
	s.mu.RLock()
	ringLen := len(s.memRing)
	s.mu.RUnlock()
	if ringLen > 64 {
		t.Fatalf("memRing did not compact stale entries: len=%d", ringLen)
	}

	// Memory-only artifact metadata map must stay bounded by maxMemArtifacts.
	memArt, err := NewStore("", 8<<20)
	if err != nil {
		t.Fatalf("NewStore memArt: %v", err)
	}
	memArt.maxMemArtifacts = 32
	var ids []string
	for i := range 80 {
		id, _, err := memArt.PersistRawArtifact("owner", fmt.Sprintf("https://example.com/%d", i), "T", fmt.Sprintf("body-%d", i), false)
		if err != nil {
			t.Fatalf("PersistRawArtifact %d: %v", i, err)
		}
		ids = append(ids, id)
	}
	memArt.mu.RLock()
	artCount := len(memArt.state.Artifacts)
	memArt.mu.RUnlock()
	if artCount > 32 {
		t.Fatalf("memory-only artifacts map exceeded cap: len=%d want <= 32", artCount)
	}
	// Newest artifact must still be readable.
	if art, status, _ := memArt.OpenArtifactText("owner", true, ids[len(ids)-1]); status != 200 || art == nil || art.Text != "body-79" {
		t.Fatalf("newest artifact unreadable after eviction: status=%d art=%+v", status, art)
	}
}

func TestArtifactSetsPruneAtomicWholeSetsAndConcurrentAccess(t *testing.T) {
	dir := t.TempDir()
	s, err := NewStore(dir, 0)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	// Two multi-block sets with distinct content so they have distinct blocks.
	oldText := strings.Repeat("old-set-line-0123456789\n", 80_000)
	newText := strings.Repeat("new-set-line-abcdefghij\n", 80_000)

	oldSum, _, err := s.StoreSet(context.Background(), "owner", "text/plain", strings.NewReader(oldText))
	if err != nil {
		t.Fatalf("StoreSet old: %v", err)
	}
	oldSHA := strings.TrimPrefix(oldSum.ID, "set:")

	// Backdate all files of oldSet by 10 minutes so oldSet is strictly older than newSet.
	oldAt := time.Now().Add(-10 * time.Minute)
	for _, f := range setFiles(t, dir) {
		if err := os.Chtimes(f, oldAt, oldAt); err != nil {
			t.Fatalf("chtimes oldSet: %v", err)
		}
	}

	// Add an orphaned unreferenced block (no index points to it).
	orphanRaw := []byte("orphan unreferenced block payload")
	orphanGZ, err := gzipCompressBytes(orphanRaw)
	if err != nil {
		t.Fatal(err)
	}
	orphanBlock := artifactset.Block{
		Blob:    sha256Hex(orphanGZ),
		Content: sha256Hex(orphanRaw),
		Bytes:   len(orphanRaw),
		Chars:   len(orphanRaw),
		Lines:   0,
	}
	if err := s.PutSetBlock("owner", orphanBlock, orphanGZ); err != nil {
		t.Fatalf("PutSetBlock orphan: %v", err)
	}
	orphanPath := s.setPath(setScope("owner"), setBlocksDir, orphanBlock.Blob)

	// Store newSet now.
	newSum, _, err := s.StoreSet(context.Background(), "owner", "text/plain", strings.NewReader(newText))
	if err != nil {
		t.Fatalf("StoreSet new: %v", err)
	}
	newSHA := strings.TrimPrefix(newSum.ID, "set:")
	newSetObj, ok := s.OpenSet("owner", true, false, newSHA)
	if !ok {
		t.Fatal("newSet did not open before prune")
	}

	// Measure exact disk size of newSet (index + its blocks).
	var newSetBytes int64
	if st, err := os.Stat(s.setPath(setScope("owner"), setIndexDir, newSHA)); err == nil {
		newSetBytes += st.Size()
	}
	for _, b := range newSetObj.Index.Blocks {
		if st, err := os.Stat(s.setPath(setScope("owner"), setBlocksDir, b.Blob)); err == nil {
			newSetBytes += st.Size()
		}
	}

	// Set disk cap to fit newSet completely, forcing orphanBlock and oldSet to be evicted.
	s.maxSetDisk = newSetBytes + 16
	s.pruneSets(time.Now().Add(2 * time.Minute))

	if _, err := os.Stat(orphanPath); !os.IsNotExist(err) {
		t.Fatalf("expected orphan block to be pruned, stat err=%v", err)
	}
	if _, ok := s.OpenSet("owner", true, false, oldSHA); ok {
		t.Fatal("expected oldSet to be pruned")
	}
	// Verify every file remaining belongs exclusively to newSet (no dangling blocks from oldSet).
	expectedFiles := 1 + len(newSetObj.Index.Blocks)
	if remaining := setFiles(t, dir); len(remaining) != expectedFiles {
		t.Fatalf("expected %d files for intact newSet, got %d: %v", expectedFiles, len(remaining), remaining)
	}
	reopened, ok := s.OpenSet("owner", true, false, newSHA)
	if !ok {
		t.Fatal("newSet must remain intact after pruning oldSet")
	}
	// Read across block boundaries of newSet to confirm zero missing blocks.
	for off := 0; off < len(newText); off += 250_000 {
		chunk, _, ok := reopened.Page(off, 4096)
		if !ok || len(chunk) == 0 {
			t.Fatalf("newSet.Page(%d) failed after prune", off)
		}
	}

	// Shared deduplicated block test: two sets share identical first block, differ in tail block.
	s2, err := NewStore(t.TempDir(), 0)
	if err != nil {
		t.Fatal(err)
	}
	sharedPrefix := strings.Repeat("shared-block-content-0123456789\n", 40_000)
	setAText := sharedPrefix + strings.Repeat("tail-alpha-11111\n", 40_000)
	setBText := sharedPrefix + strings.Repeat("tail-bravo-22222\n", 40_000)
	sumA, _, err := s2.StoreSet(context.Background(), "owner", "text/plain", strings.NewReader(setAText))
	if err != nil {
		t.Fatal(err)
	}
	shaA := strings.TrimPrefix(sumA.ID, "set:")
	// Age setA's index and blocks.
	ageA := time.Now().Add(-5 * time.Minute)
	for _, f := range setFiles(t, s2.DataDir()) {
		_ = os.Chtimes(f, ageA, ageA)
	}
	sumB, _, err := s2.StoreSet(context.Background(), "owner", "text/plain", strings.NewReader(setBText))
	if err != nil {
		t.Fatal(err)
	}
	shaB := strings.TrimPrefix(sumB.ID, "set:")
	openB, ok := s2.OpenSet("owner", true, false, shaB)
	if !ok {
		t.Fatal("setB failed to open")
	}
	var setBBytes int64
	if st, err := os.Stat(s2.setPath(setScope("owner"), setIndexDir, shaB)); err == nil {
		setBBytes += st.Size()
	}
	for _, b := range openB.Index.Blocks {
		if st, err := os.Stat(s2.setPath(setScope("owner"), setBlocksDir, b.Blob)); err == nil {
			setBBytes += st.Size()
		}
	}
	s2.maxSetDisk = setBBytes + 16
	s2.pruneSets(time.Now().Add(2 * time.Minute))
	if _, ok := s2.OpenSet("owner", true, false, shaA); ok {
		t.Fatal("expected older setA to be evicted")
	}
	openBAfter, ok := s2.OpenSet("owner", true, false, shaB)
	if !ok {
		t.Fatal("setB must still open after evicting setA")
	}
	for off := 0; off < len(setBText); off += 500_000 {
		chunk, _, ok := openBAfter.Page(off, 4096)
		if !ok || len(chunk) == 0 {
			t.Fatalf("setB lost shared block at offset %d after evicting setA", off)
		}
	}

	// Concurrent readers, writers, and pruners must remain race-free.
	s3, err := NewStore(t.TempDir(), 0)
	if err != nil {
		t.Fatal(err)
	}
	s3.maxSetDisk = 64 << 10
	var wg sync.WaitGroup
	for g := range 4 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			payload := strings.Repeat(fmt.Sprintf("worker-%d-content-line\n", id), 500)
			for i := range 10 {
				sum, _, err := s3.StoreSet(context.Background(), fmt.Sprintf("user-%d", id), "text/plain", strings.NewReader(payload+fmt.Sprintf("-%d", i)))
				if err != nil {
					t.Errorf("StoreSet: %v", err)
					return
				}
				if set, ok := s3.OpenSet(fmt.Sprintf("user-%d", id), false, true, strings.TrimPrefix(sum.ID, "set:")); ok {
					_, _, _ = set.Page(0, 256)
				}
				s3.pruneSets(time.Now().Add(time.Duration(i+2) * time.Minute))
			}
		}(g)
	}
	wg.Wait()
}

func TestTrackerManagerNotModifiedPersistsFetchedAt(t *testing.T) {
	body := buildValidEasyPrivacyFixture("2026120101", 5500)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("If-None-Match") == `"ep-304"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("ETag", `"ep-304"`)
		_, _ = io.WriteString(w, body)
	}))
	defer srv.Close()

	dir := t.TempDir()
	store, err := NewStore(dir, 0)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	tm, err := NewTrackerManager(TrackerConfig{
		Store:         store,
		SourceURL:     srv.URL,
		RefreshMaxAge: 24 * time.Hour,
	})
	if err != nil {
		t.Fatalf("NewTrackerManager: %v", err)
	}
	if updated, err := tm.RefreshNow(context.Background()); err != nil || !updated {
		t.Fatalf("initial RefreshNow: updated=%v err=%v", updated, err)
	}

	// Simulate an aged FetchedAt (48h old) so needsScheduledRefresh becomes true.
	staleMs := time.Now().UTC().Add(-48 * time.Hour).UnixMilli()
	tm.mu.Lock()
	tm.meta.FetchedAt = staleMs
	staleMeta := tm.meta
	tm.mu.Unlock()
	rawMeta, _ := json.Marshal(staleMeta)
	store.SetSetting(trackerMetaSetting, string(rawMeta))

	if !tm.needsScheduledRefresh() {
		t.Fatal("expected needsScheduledRefresh() == true for 48h-stale metadata")
	}

	// Conditional refresh returns 304 Not Modified; FetchedAt must advance and persist.
	before304 := time.Now().UTC().UnixMilli()
	updated, err := tm.RefreshNow(context.Background())
	if err != nil || updated {
		t.Fatalf("304 RefreshNow: updated=%v err=%v", updated, err)
	}
	if tm.needsScheduledRefresh() {
		t.Fatal("needsScheduledRefresh() must be false after 304 Not Modified")
	}
	gotFetchedAt, _ := tm.Status()["fetchedAt"].(int64)
	if gotFetchedAt < before304 {
		t.Fatalf("in-memory fetchedAt=%d did not advance past %d", gotFetchedAt, before304)
	}

	// Reload from disk into a fresh Store + TrackerManager and verify persisted FetchedAt.
	store2, err := NewStore(dir, 0)
	if err != nil {
		t.Fatalf("NewStore reload: %v", err)
	}
	tm2, err := NewTrackerManager(TrackerConfig{
		Store:         store2,
		SourceURL:     srv.URL,
		RefreshMaxAge: 24 * time.Hour,
	})
	if err != nil {
		t.Fatalf("NewTrackerManager reload: %v", err)
	}
	if tm2.needsScheduledRefresh() {
		t.Fatal("reloaded TrackerManager still thinks refresh is needed after persisted 304")
	}
	reloadedFetchedAt, _ := tm2.Status()["fetchedAt"].(int64)
	if reloadedFetchedAt != gotFetchedAt {
		t.Fatalf("reloaded fetchedAt=%d, want %d", reloadedFetchedAt, gotFetchedAt)
	}
	if hits.Load() != 2 {
		t.Fatalf("expected exactly 2 HTTP requests (initial 200 + conditional 304), got %d", hits.Load())
	}
}
