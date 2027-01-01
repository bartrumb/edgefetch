package hubstore

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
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

func TestPhotoCacheGivesItsPlacesToHitsWithAPicture(t *testing.T) {
	store, err := NewStore("", 8<<20)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/robots.txt" {
			return httpResp(404, nil, nil), nil
		}
		return httpResp(200, makeTestPNG(10, 10), map[string]string{"Content-Type": "image/png"}), nil
	})}
	var hits []websearch.Result
	for i := range DefaultPhotoMaxItems {
		hits = append(hits, websearch.Result{URL: fmt.Sprintf("https://page.example.com/%d", i)})
	}
	for i := range DefaultPhotoMaxItems + 2 {
		hits = append(hits, websearch.Result{ImageURL: fmt.Sprintf("https://h%d.example.com/p.png", i)})
	}
	out := CacheSearchPhotos(context.Background(), hits, PhotoCacheOptions{Store: store, Client: client, Robots: politeness.NewRegistry()})
	for i, hit := range out {
		switch {
		case i < DefaultPhotoMaxItems:
			if hit.PhotoSHA256 != "" || hit.PhotoSkipped != "" {
				t.Errorf("hit %d has no picture, got sha=%q skipped=%q", i, hit.PhotoSHA256, hit.PhotoSkipped)
			}
		case i < 2*DefaultPhotoMaxItems:
			if hit.PhotoSHA256 == "" {
				t.Errorf("hit %d: picture not cached, skipped=%q", i, hit.PhotoSkipped)
			}
		default:
			if hit.PhotoSHA256 != "" || hit.PhotoSkipped != "over_limit" {
				t.Errorf("hit %d is past the limit, got sha=%q skipped=%q", i, hit.PhotoSHA256, hit.PhotoSkipped)
			}
		}
	}
}

// Three hits on three hosts whose pictures all redirect to one host: that host is asked once per pause, not three times
// at once.
func TestPhotoFetchesThatMeetOnOneHostKeepItsPause(t *testing.T) {
	var mu sync.Mutex
	var cdnAt []time.Time
	site := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/robots.txt":
			http.NotFound(w, r)
		case r.Host != "cdn.example.com":
			http.Redirect(w, r, "https://cdn.example.com"+r.URL.Path, http.StatusFound)
		default:
			mu.Lock()
			cdnAt = append(cdnAt, time.Now())
			mu.Unlock()
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(append(makeTestPNG(10, 10), r.URL.Path...))
		}
	}))
	defer site.Close()
	client := site.Client()
	client.Transport.(*http.Transport).DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, site.Listener.Addr().String())
	}
	client.Transport.(*http.Transport).TLSClientConfig.InsecureSkipVerify = true // the test server's certificate is for 127.0.0.1

	store, err := NewStore("", 8<<20)
	if err != nil {
		t.Fatal(err)
	}
	var hits []websearch.Result
	for _, host := range []string{"a", "b", "c"} {
		hits = append(hits, websearch.Result{ImageURL: "https://" + host + ".example.com/" + host + ".png"})
	}
	out := CacheSearchPhotos(context.Background(), hits, PhotoCacheOptions{Store: store, Client: client, Robots: politeness.NewRegistry()})
	for i, hit := range out {
		if hit.PhotoSHA256 == "" {
			t.Errorf("hit %d: picture not cached, skipped=%q", i, hit.PhotoSkipped)
		}
	}
	if len(cdnAt) != 3 {
		t.Fatalf("cdn.example.com got %d picture requests, want 3", len(cdnAt))
	}
	for i := 1; i < len(cdnAt); i++ {
		if gap := cdnAt[i].Sub(cdnAt[i-1]); gap < minPhotoHostPause-50*time.Millisecond {
			t.Errorf("requests %d and %d to cdn.example.com came %v apart, want the host's pause of %v", i, i+1, gap, minPhotoHostPause)
		}
	}
}

func TestPhotoRobotsFollowTheCrawlersRules(t *testing.T) {
	redirect := func(to string) *http.Response { return httpResp(302, nil, map[string]string{"Location": to}) }
	chain := 0
	cases := []struct {
		name        string
		robots      func(r *http.Request) (*http.Response, error)
		wantSkipped string
	}{
		{"the file does not arrive in time", func(r *http.Request) (*http.Response, error) {
			<-r.Context().Done()
			return nil, r.Context().Err()
		}, ""},
		{"the connection is refused", func(*http.Request) (*http.Response, error) { return nil, errors.New("dial tcp: connection refused") }, ""},
		{"a redirect without an address", func(*http.Request) (*http.Response, error) { return httpResp(302, nil, nil), nil }, ""},
		{"a redirect to what is no address", func(*http.Request) (*http.Response, error) { return redirect("https://a b/robots.txt"), nil }, ""},
		{"there is no file", func(*http.Request) (*http.Response, error) { return httpResp(404, nil, nil), nil }, ""},
		{"four redirects to the file", func(r *http.Request) (*http.Response, error) {
			if chain++; chain <= 4 {
				return redirect(fmt.Sprintf("https://img.example.com/step-%d", chain)), nil
			}
			return httpResp(200, []byte("User-agent: *\nAllow: /\n"), nil), nil
		}, ""},
		{"the file disallows the picture", func(*http.Request) (*http.Response, error) {
			return httpResp(200, []byte("User-agent: *\nDisallow: /a.png\n"), nil), nil
		}, "robots_disallowed"},
		{"the server fails", func(*http.Request) (*http.Response, error) { return httpResp(500, nil, nil), nil }, "robots_unreachable"},
		{"a redirect to a private address", func(*http.Request) (*http.Response, error) { return redirect("https://10.0.0.1/robots.txt"), nil }, "robots_unreachable"},
		{"a redirect to the same file without TLS", func(*http.Request) (*http.Response, error) {
			return redirect("http://img.example.com/robots.txt"), nil
		}, "robots_unreachable"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store, err := NewStore("", 8<<20)
			if err != nil {
				t.Fatal(err)
			}
			client := &http.Client{Timeout: 200 * time.Millisecond, Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Scheme != "https" || r.URL.Host != "img.example.com" {
					t.Errorf("requested %s", r.URL)
				}
				if r.URL.Path != "/a.png" {
					return tc.robots(r)
				}
				return httpResp(200, makeTestPNG(10, 10), map[string]string{"Content-Type": "image/png"}), nil
			})}
			out := CacheSearchPhotos(context.Background(), []websearch.Result{{ImageURL: "https://img.example.com/a.png"}},
				PhotoCacheOptions{Store: store, Client: client, Robots: politeness.NewRegistry()})
			if out[0].PhotoSkipped != tc.wantSkipped || (out[0].PhotoSHA256 != "") != (tc.wantSkipped == "") {
				t.Fatalf("skipped=%q cached=%t, want skipped=%q", out[0].PhotoSkipped, out[0].PhotoSHA256 != "", tc.wantSkipped)
			}
		})
	}
}

func TestPhotoCacheRemovesAPictureWithTheLastEntryThatNamesIt(t *testing.T) {
	for _, onDisk := range []bool{false, true} {
		dir := ""
		if onDisk {
			dir = t.TempDir()
		}
		store, err := NewStore(dir, 8<<20)
		if err != nil {
			t.Fatal(err)
		}
		pictures := map[string][]byte{"/one.png": makeTestPNG(1, 1), "/same.png": makeTestPNG(1, 1)}
		client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/robots.txt" {
				return httpResp(404, nil, nil), nil
			}
			return httpResp(200, pictures[r.URL.Path], map[string]string{"Content-Type": "image/png"}), nil
		})}
		search := func(urls ...string) []websearch.Result {
			var hits []websearch.Result
			for _, u := range urls {
				hits = append(hits, websearch.Result{ImageURL: u})
			}
			return CacheSearchPhotos(context.Background(), hits, PhotoCacheOptions{Store: store, Client: client, Robots: politeness.NewRegistry(), NoCache: true})
		}
		stored := func(hit websearch.Result) bool {
			_, status, _ := store.OpenArtifactText("", true, hit.ArtifactID)
			return status == 200
		}
		first := search("https://a.example.com/one.png", "https://b.example.com/same.png")
		if first[0].PhotoSHA256 == "" || first[0].ArtifactID != first[1].ArtifactID {
			t.Fatalf("onDisk=%t: want one stored picture for both hits, got %+v", onDisk, first)
		}
		// One address gets a new picture: the old one stays for the other address.
		pictures["/one.png"] = makeTestPNG(2, 2)
		second := search("https://a.example.com/one.png")
		if second[0].PhotoSHA256 == first[0].PhotoSHA256 || !stored(second[0]) || !stored(first[1]) {
			t.Fatalf("onDisk=%t: the picture still in use must stay, got %+v", onDisk, second)
		}
		// The other address changes too: nothing names the first picture, so it goes.
		pictures["/same.png"] = makeTestPNG(3, 3)
		third := search("https://b.example.com/same.png")
		if !stored(third[0]) || !stored(second[0]) {
			t.Fatalf("onDisk=%t: the pictures in use must stay", onDisk)
		}
		if stored(first[0]) {
			t.Fatalf("onDisk=%t: a picture that no entry names is still stored", onDisk)
		}
		store.mu.RLock()
		blobs := len(store.state.Blobs)
		store.mu.RUnlock()
		if blobs != 2 {
			t.Fatalf("onDisk=%t: %d stored blobs, want the 2 in use", onDisk, blobs)
		}
	}
}
