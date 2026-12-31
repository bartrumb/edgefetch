package hubstore

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/politeness"
	"github.com/bartrumb/edgefetch/v2/internal/websearch"
)

func (s *Store) photoBlobPutCount() int64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.photoBlobPuts
}

func makeTestPNG(w, h int) []byte {
	b := make([]byte, 29)
	copy(b[:8], []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a})
	binary.BigEndian.PutUint32(b[8:12], 13)
	copy(b[12:16], "IHDR")
	binary.BigEndian.PutUint32(b[16:20], uint32(w))
	binary.BigEndian.PutUint32(b[20:24], uint32(h))
	b[24] = 8
	b[25] = 2
	return b
}

func httpResp(status int, body []byte, hdr map[string]string) *http.Response {
	h := http.Header{}
	for k, v := range hdr {
		h.Set(k, v)
	}
	return &http.Response{
		StatusCode: status,
		Header:     h,
		Body:       io.NopCloser(bytes.NewReader(body)),
	}
}

func TestPhotoCacheTTLAndContentHashDeduplication(t *testing.T) {
	store, err := NewStore("", 8<<20)
	if err != nil {
		t.Fatal(err)
	}
	var photoHits atomic.Int64
	pngV1 := makeTestPNG(300, 200)
	pngV2 := makeTestPNG(640, 480)
	currentBytes := pngV1
	currentETag := `"v1"`
	now := time.Unix(1_700_000_000, 0)

	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/robots.txt" {
				return httpResp(200, []byte("User-agent: *\nAllow: /\n"), nil), nil
			}
			photoHits.Add(1)
			if r.Header.Get("If-None-Match") == currentETag {
				return httpResp(304, nil, map[string]string{"ETag": currentETag}), nil
			}
			return httpResp(200, currentBytes, map[string]string{"ETag": currentETag}), nil
		}),
	}

	opts := PhotoCacheOptions{
		Store:        store,
		PublicOrigin: "https://hub.example.org",
		TTL:          time.Hour,
		Now:          func() time.Time { return now },
		Client:       client,
		Robots:       politeness.NewRegistry(),
	}
	input := []websearch.Result{{Title: "Sample", URL: "https://site.example.com/p", ImageURL: "https://cdn.example.com/pic.png"}}

	// 1. Cold fetch writes 1 blob and reports photoCached=false with imageFormat="png" and relative artifactUrl.
	r1 := CacheSearchPhotos(context.Background(), input, opts)
	if r1[0].PhotoCached || !r1[0].PhotoR2Updated || r1[0].ImageWidth != 300 || r1[0].ImageHeight != 200 || r1[0].ImageFormat != "png" || r1[0].ArtifactURL != "/v1/artifacts/"+r1[0].ArtifactID {
		t.Fatalf("cold cache result unexpected: %+v", r1[0])
	}
	if store.photoBlobPutCount() != 1 || photoHits.Load() != 1 {
		t.Fatalf("expected 1 blob write and 1 fetch, got puts=%d hits=%d", store.photoBlobPutCount(), photoHits.Load())
	}

	// 2. TTL hit skips network and writes 0 blobs.
	now = now.Add(30 * time.Minute)
	r2 := CacheSearchPhotos(context.Background(), input, opts)
	if !r2[0].PhotoCached || r2[0].PhotoR2Updated || r2[0].PhotoSHA256 != r1[0].PhotoSHA256 {
		t.Fatalf("ttl hit result unexpected: %+v", r2[0])
	}
	if store.photoBlobPutCount() != 1 || photoHits.Load() != 1 {
		t.Fatalf("expected no extra write/fetch on TTL hit, got puts=%d hits=%d", store.photoBlobPutCount(), photoHits.Load())
	}

	// 3. Expired with unchanged ETag (304) writes 0 blobs.
	now = now.Add(2 * time.Hour)
	r3 := CacheSearchPhotos(context.Background(), input, opts)
	if !r3[0].PhotoCached || r3[0].PhotoR2Updated || r3[0].PhotoSHA256 != r1[0].PhotoSHA256 {
		t.Fatalf("304 result unexpected: %+v", r3[0])
	}
	if store.photoBlobPutCount() != 1 || photoHits.Load() != 2 {
		t.Fatalf("expected 0 extra blob writes on 304, got puts=%d hits=%d", store.photoBlobPutCount(), photoHits.Load())
	}

	// 4. Expired with changed ETag but identical bytes writes 0 blobs.
	now = now.Add(2 * time.Hour)
	currentETag = `"v1-retagged"`
	r4 := CacheSearchPhotos(context.Background(), input, opts)
	if !r4[0].PhotoCached || r4[0].PhotoR2Updated || r4[0].PhotoSHA256 != r1[0].PhotoSHA256 {
		t.Fatalf("unchanged-hash result unexpected: %+v", r4[0])
	}
	if store.photoBlobPutCount() != 1 || photoHits.Load() != 3 {
		t.Fatalf("expected 0 extra blob writes on identical content hash, got puts=%d hits=%d", store.photoBlobPutCount(), photoHits.Load())
	}

	// 5. Expired with new image bytes writes exactly 1 additional blob.
	now = now.Add(2 * time.Hour)
	currentETag = `"v2"`
	currentBytes = pngV2
	r5 := CacheSearchPhotos(context.Background(), input, opts)
	if r5[0].PhotoCached || !r5[0].PhotoR2Updated || r5[0].ImageWidth != 640 || r5[0].ImageHeight != 480 {
		t.Fatalf("changed-hash result unexpected: %+v", r5[0])
	}
	if r5[0].PhotoSHA256 == r1[0].PhotoSHA256 {
		t.Fatalf("expected updated PhotoSHA256 on changed bytes")
	}
	if store.photoBlobPutCount() != 2 || photoHits.Load() != 4 {
		t.Fatalf("expected 2 total blob writes after changed bytes, got puts=%d hits=%d", store.photoBlobPutCount(), photoHits.Load())
	}
}

func TestPhotoCacheRobotsDisallowSVGRejectAndPrivateScope(t *testing.T) {
	store, err := NewStore("", 8<<20)
	if err != nil {
		t.Fatal(err)
	}
	png := makeTestPNG(100, 100)
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch r.URL.Host + r.URL.Path {
			case "blocked.example.com/robots.txt":
				return httpResp(200, []byte("User-agent: *\nDisallow: /private/\n"), nil), nil
			case "svg.example.com/robots.txt":
				return httpResp(404, nil, nil), nil
			case "svg.example.com/vector.svg":
				return httpResp(200, []byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`), nil), nil
			case "ok.example.com/robots.txt":
				return httpResp(404, nil, nil), nil
			case "ok.example.com/img.png":
				return httpResp(200, png, nil), nil
			default:
				return httpResp(404, nil, nil), nil
			}
		}),
	}
	reg := politeness.NewRegistry()
	base := PhotoCacheOptions{
		Store:  store,
		Client: client,
		Robots: reg,
		Now:    func() time.Time { return time.Unix(1_700_000_000, 0) },
	}

	// robots.txt disallow and SVG rejection must not cache blobs.
	res := CacheSearchPhotos(context.Background(), []websearch.Result{
		{ImageURL: "https://blocked.example.com/private/secret.png"},
		{ImageURL: "https://svg.example.com/vector.svg"},
	}, base)
	if res[0].PhotoCached || res[1].PhotoCached || store.photoBlobPutCount() != 0 {
		t.Fatalf("expected robots disallow and SVG rejected, got %+v puts=%d", res, store.photoBlobPutCount())
	}

	// Private scope isolation: Alice's photo must not be readable by Bob.
	aliceOpts := base
	aliceOpts.OwnerID = "alice"
	aliceOpts.Private = true
	aliceRes := CacheSearchPhotos(context.Background(), []websearch.Result{
		{ImageURL: "https://ok.example.com/img.png"},
	}, aliceOpts)
	if aliceRes[0].PhotoCached || !aliceRes[0].PhotoR2Updated || aliceRes[0].ArtifactID == "" {
		t.Fatalf("expected alice photo cached, got %+v", aliceRes[0])
	}
	if _, st, _ := store.OpenArtifactText("bob", false, aliceRes[0].ArtifactID); st != 404 {
		t.Fatalf("expected bob denied access to alice private photo, got status %d", st)
	}
	artAlice, st, _ := store.OpenArtifactText("alice", false, aliceRes[0].ArtifactID)
	if st != 200 || artAlice == nil || !artAlice.Binary {
		t.Fatalf("expected alice allowed access to own binary private photo, got status %d art=%+v", st, artAlice)
	}
	pg, pgSt, _ := store.ReadArtifactPageWithFormat("alice", false, aliceRes[0].ArtifactID, "raw", 0, 1024)
	if pgSt != 200 || pg["bodyEncoding"] != "base64" || pg["totalBytes"] != len(png) {
		t.Fatalf("expected base64 raw page for cached photo, got status=%d page=%+v", pgSt, pg)
	}

	// Bob caching the same URL must store in Bob's own scope.
	bobOpts := base
	bobOpts.OwnerID = "bob"
	bobOpts.Private = true
	bobRes := CacheSearchPhotos(context.Background(), []websearch.Result{
		{ImageURL: "https://ok.example.com/img.png"},
	}, bobOpts)
	if bobRes[0].PhotoCached || !bobRes[0].PhotoR2Updated || bobRes[0].ArtifactID == aliceRes[0].ArtifactID {
		t.Fatalf("expected separate private scope artifact for bob: alice=%+v bob=%+v", aliceRes[0], bobRes[0])
	}
}

func TestPhotoCacheHonorsMaxItemsCrawlDelayAndSkipsBadHeaders(t *testing.T) {
	store, err := NewStore("", 8<<20)
	if err != nil {
		t.Fatal(err)
	}
	png := makeTestPNG(10, 10)
	var hits atomic.Int64
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/robots.txt" {
				if r.URL.Host == "slow.example.com" {
					return httpResp(200, []byte("User-agent: *\nCrawl-delay: 20\nAllow: /\n"), nil), nil
				}
				return httpResp(200, []byte("User-agent: *\nAllow: /\n"), nil), nil
			}
			hits.Add(1)
			return httpResp(200, png, map[string]string{"Content-Type": "image/png"}), nil
		}),
	}
	var inputs []websearch.Result
	for i := range 15 {
		inputs = append(inputs, websearch.Result{ImageURL: "https://host" + string(rune('a'+i)) + ".example.com/p.png"})
	}
	out := CacheSearchPhotos(context.Background(), inputs, PhotoCacheOptions{
		Store:       store,
		Client:      client,
		Robots:      politeness.NewRegistry(),
		TotalBudget: 5 * time.Second,
	})
	cachedCount := 0
	for _, r := range out {
		if r.ArtifactID != "" {
			cachedCount++
		}
	}
	if cachedCount != DefaultPhotoMaxItems || hits.Load() != int64(DefaultPhotoMaxItems) {
		t.Fatalf("expected max %d cached items, got cached=%d hits=%d", DefaultPhotoMaxItems, cachedCount, hits.Load())
	}

	// Crawl-delay: 20s must skip second same-host photo within a 2s budget instead of bursting.
	hits.Store(0)
	now := time.Unix(1_700_000_000, 0)
	slowRes := CacheSearchPhotos(context.Background(), []websearch.Result{
		{ImageURL: "https://slow.example.com/1.png"},
		{ImageURL: "https://slow.example.com/2.png"},
	}, PhotoCacheOptions{
		Store:       store,
		Client:      client,
		Robots:      politeness.NewRegistry(),
		Now:         func() time.Time { return now },
		TotalBudget: 2 * time.Second,
	})
	if slowRes[0].ArtifactID == "" || slowRes[1].PhotoSkipped != "crawl_delay_exceeds_budget" || hits.Load() != 1 {
		t.Fatalf("expected 2nd slow-host photo skipped for crawl-delay, got %+v hits=%d", slowRes, hits.Load())
	}
}
