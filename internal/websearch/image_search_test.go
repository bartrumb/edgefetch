package websearch

import (
	"encoding/binary"
	"encoding/json"
	"slices"
	"testing"
)

func TestRequestedSourceGroups(t *testing.T) {
	got := RequestedSourceGroups([]any{
		"images",
		map[string]any{"type": "web"},
		"NEWS",
		map[string]any{"type": "image"},
		"unknown",
	})
	want := []string{"images", "web", "news"}
	if !slices.Equal(got, want) {
		t.Fatalf("RequestedSourceGroups = %v, want %v", got, want)
	}
	if empty := RequestedSourceGroups(nil); len(empty) != 0 {
		t.Fatalf("expected empty slice, got %v", empty)
	}
}

func TestPlanImageSearchRoutingAndDerivedConfig(t *testing.T) {
	in := PlanInput{
		Payload:       json.RawMessage(`{"query":"alpine lake","sources":[{"type":"images"}]}`),
		Configured:    map[string]bool{"serper": true, "brave": true, "searxng": true},
		DefaultMode:   "rrf",
		DirectSurface: true,
	}
	plan := MakePlan(in)
	if !plan.OK {
		t.Fatalf("unexpected plan error: %+v", plan)
	}
	if plan.SearchType != "images" || !plan.CacheImages {
		t.Fatalf("expected SearchType=images CacheImages=true, got %+v", plan)
	}
	if plan.CanEdgeMap || plan.Wikipedia.Resolver {
		t.Fatalf("expected edge map and wikipedia disabled for image search")
	}
	if len(plan.Phases) != 1 || !slices.Equal(plan.Phases[0], []string{"serper-images", "brave-images", "searxng-images"}) {
		t.Fatalf("unexpected RRF phases: %v", plan.Phases)
	}
	if len(plan.Fallback) != 0 {
		t.Fatalf("expected empty fallback for image search, got %v", plan.Fallback)
	}
	// Caller's Configured map must not be mutated.
	if in.Configured["serper-images"] {
		t.Fatalf("MakePlan mutated caller Configured map")
	}

	// Explicit cacheImages: false and waterfall mode.
	wf := MakePlan(PlanInput{
		Payload:    json.RawMessage(`{"query":"forest","searchType":"images","cacheImages":false,"mode":"waterfall"}`),
		Configured: map[string]bool{"serper": true, "brave": true, "searxng": true},
	})
	if wf.CacheImages {
		t.Fatalf("expected CacheImages=false when explicitly disabled")
	}
	wantWF := [][]string{{"serper-images"}, {"brave-images"}, {"searxng-images"}}
	if len(wf.Phases) != len(wantWF) {
		t.Fatalf("unexpected waterfall phases: %v", wf.Phases)
	}
	for i := range wantWF {
		if !slices.Equal(wf.Phases[i], wantWF[i]) {
			t.Fatalf("phase %d = %v, want %v", i, wf.Phases[i], wantWF[i])
		}
	}

	// Shared monthly budget cap inheritance from base provider.
	capped := MakePlan(PlanInput{
		Payload:       json.RawMessage(`{"query":"river","providers":["serper-images","searxng-images"]}`),
		Configured:    map[string]bool{"serper": true, "searxng": true},
		MonthCaps:     map[string]string{"serper": "1.00"},
		MonthSpentUSD: map[string]float64{"serper": 0.60, "serper-images": 0.45},
		SpendKnown:    true,
	})
	if !capped.OK || capped.SearchType != "images" {
		t.Fatalf("expected image plan OK, got %+v", capped)
	}
	if len(capped.Phases) != 1 || !slices.Equal(capped.Phases[0], []string{"searxng-images"}) {
		t.Fatalf("expected serper-images skipped due to combined cap, got phases=%v skipped=%+v", capped.Phases, capped.Skipped)
	}
}

func TestParseImageProvidersAndHTMLFallback(t *testing.T) {
	serperBody := `{
		"images": [{
			"title": "Mountain Peak",
			"imageUrl": "https://cdn.example.com/peak.jpg?w=1200&token=abc",
			"thumbnailUrl": "https://thumb.example.com/peak_sm.jpg",
			"imageWidth": 1200,
			"imageHeight": 800,
			"link": "https://photos.example.com/peak",
			"source": "Example Photos",
			"domain": "photos.example.com"
		}, {
			"title": "Invalid image scheme",
			"imageUrl": "ftp://cdn.example.com/bad.jpg",
			"link": "https://photos.example.com/bad"
		}]
	}`
	sr := ParseReply("serper-images", Input{Query: "peak", Count: 5}, 200, "", []byte(serperBody))
	if sr.Error != "" || len(sr.Hits) != 1 {
		t.Fatalf("serper-images reply = %+v", sr)
	}
	h := sr.Hits[0]
	if h.ImageURL != "https://cdn.example.com/peak.jpg?w=1200&token=abc" {
		t.Fatalf("ImageURL lost query params: %q", h.ImageURL)
	}
	if h.ImageWidth != 1200 || h.ImageHeight != 800 || h.Source != "photos.example.com" {
		t.Fatalf("unexpected hit metadata: %+v", h)
	}

	braveBody := `{
		"results": [{
			"title": "Ocean Wave",
			"url": "https://ocean.example.org/wave",
			"source": "Ocean Archive",
			"thumbnail": {"src": "https://imgs.search.brave.com/thumb.jpg"},
			"properties": {"url": "https://cdn.ocean.example.org/wave.webp", "width": "1600", "height": "900", "format": "webp"}
		}]
	}`
	br := ParseReply("brave-images", Input{Query: "wave", Count: 5}, 200, "", []byte(braveBody))
	if br.Error != "" || len(br.Hits) != 1 {
		t.Fatalf("brave-images reply = %+v", br)
	}
	if br.Hits[0].ImageFormat != "webp" || br.Hits[0].ImageWidth != 1600 || br.Hits[0].ImageHeight != 900 {
		t.Fatalf("unexpected brave hit: %+v", br.Hits[0])
	}

	searxBody := `{
		"results": [{
			"url": "https://gallery.example.net/sky",
			"title": "Night Sky",
			"content": "Clear view",
			"img_src": "https://cdn.gallery.example.net/sky.png",
			"thumbnail_src": "https://cdn.gallery.example.net/sky-t.png",
			"resolution": "1920 x 1080",
			"img_format": "png",
			"source": "wikimedia"
		}]
	}`
	sx := ParseReply("searxng-images", Input{Query: "sky", Count: 5}, 200, "", []byte(searxBody))
	if sx.Error != "" || len(sx.Hits) != 1 {
		t.Fatalf("searxng-images reply = %+v", sx)
	}
	if sx.Hits[0].ImageWidth != 1920 || sx.Hits[0].ImageHeight != 1080 || sx.Hits[0].ImageFormat != "png" {
		t.Fatalf("unexpected searxng hit: %+v", sx.Hits[0])
	}

	htmlPage := `<html><body>
	<article class="result result-images">
		<a href="https://site.example.com/item/1">
			<img class="thumbnail" src="https://thumbs.example.com/1.jpg" alt="Sunset Photo" />
			<span class="title">Sunset Photo</span>
		</a>
		<div class="detail">
			<a href="https://full.example.com/1.jpg" class="result-images-source">full</a>
			<span class="resolution">1024x768</span>
		</div>
	</article>
	</body></html>`
	hr := ParseHTMLReply("searxng-images", Input{Query: "sunset", Count: 5}, 200, []byte(htmlPage))
	if hr.Error != "" || len(hr.Hits) != 1 {
		t.Fatalf("searxng-images HTML reply = %+v", hr)
	}
	if hr.Hits[0].ImageURL != "https://full.example.com/1.jpg" || hr.Hits[0].ThumbnailURL != "https://thumbs.example.com/1.jpg" || hr.Hits[0].ImageWidth != 1024 || hr.Hits[0].ImageHeight != 768 {
		t.Fatalf("unexpected HTML image hit: %+v", hr.Hits[0])
	}
}

func TestFuseImageResultsDeduplicatesAndPreservesFields(t *testing.T) {
	lists := []List{
		{
			Provider: "serper-images",
			Items: []Item{{
				URL:      "https://blog.example.com/post-a",
				Title:    "Bridge",
				ImageURL: "https://cdn.example.com/bridge.jpg",
				Source:   "blog.example.com",
			}},
		},
		{
			Provider: "brave-images",
			Items: []Item{{
				URL:          "https://other.example.org/bridge-page",
				Title:        "Bridge Photo",
				ImageURL:     "https://www.cdn.example.com/bridge.jpg",
				ThumbnailURL: "https://thumb.example.org/bridge.jpg",
				ImageWidth:   1400,
				ImageHeight:  900,
				ImageFormat:  "jpeg",
			}},
		},
	}
	fused := Fuse(FuseInput{Lists: lists, SearchType: "images", Query: "bridge", MaxResults: 5})
	if len(fused) != 1 {
		t.Fatalf("expected 1 deduplicated image entry, got %d: %+v", len(fused), fused)
	}
	if len(fused[0].Providers) != 2 || fused[0].ImageWidth != 1400 || fused[0].ThumbnailURL == "" || fused[0].ImageFormat != "jpeg" {
		t.Fatalf("unexpected merged image entry: %+v", fused[0])
	}
	res := Finalize(fused, 5, nil, nil, FinalizeOptions{Detail: DetailCompact})
	if len(res) != 1 || res[0].ImageURL == "" || res[0].ImageWidth != 1400 || res[0].ImageFormat != "jpeg" {
		t.Fatalf("compact detail dropped image fields: %+v", res)
	}

	// IncludeDomains falls back to ImageURL host when landing host differs.
	filtered := Fuse(FuseInput{
		Lists:      lists,
		Filters:    Filters{IncludeDomains: []string{"cdn.example.com"}},
		SearchType: "images",
		Query:      "bridge",
		MaxResults: 5,
	})
	if len(filtered) != 1 {
		t.Fatalf("expected IncludeDomains fallback to match ImageURL host, got %d", len(filtered))
	}
}

func TestInspectPhotoAndValidateURL(t *testing.T) {
	// PNG 320x240
	png := make([]byte, 24)
	copy(png[:8], pngMagic)
	binary.BigEndian.PutUint32(png[8:12], 13)
	copy(png[12:16], "IHDR")
	binary.BigEndian.PutUint32(png[16:20], 320)
	binary.BigEndian.PutUint32(png[20:24], 240)
	if info := InspectPhoto(png); !info.Valid || info.MimeType != "image/png" || info.Width != 320 || info.Height != 240 {
		t.Fatalf("unexpected PNG info: %+v", info)
	}

	// GIF 120x80 (minimal valid logical screen descriptor + trailer)
	gif := make([]byte, 14)
	copy(gif[:6], gif89a)
	binary.LittleEndian.PutUint16(gif[6:8], 120)
	binary.LittleEndian.PutUint16(gif[8:10], 80)
	gif[13] = 0x3b
	if info := InspectPhoto(gif); !info.Valid || info.MimeType != "image/gif" || info.Width != 120 || info.Height != 80 {
		t.Fatalf("unexpected GIF info: %+v", info)
	}

	// JPEG 640x480 SOF0
	jpeg := []byte{
		0xff, 0xd8, 0xff, 0xe0, 0x00, 0x04, 0x00, 0x00,
		0xff, 0xc0, 0x00, 0x0b, 0x08, 0x01, 0xe0, 0x02, 0x80, 0x01, 0x01, 0x11, 0x00,
	}
	if info := InspectPhoto(jpeg); !info.Valid || info.MimeType != "image/jpeg" || info.Width != 640 || info.Height != 480 {
		t.Fatalf("unexpected JPEG info: %+v", info)
	}

	// WebP VP8L 64x32
	webp := make([]byte, 25)
	copy(webp[0:4], "RIFF")
	copy(webp[8:12], "WEBP")
	copy(webp[12:16], "VP8L")
	webp[20] = 0x2f
	bits := uint32(63) | (uint32(31) << 14)
	binary.LittleEndian.PutUint32(webp[21:25], bits)
	if info := InspectPhoto(webp); !info.Valid || info.MimeType != "image/webp" || info.Width != 64 || info.Height != 32 {
		t.Fatalf("unexpected WebP info: %+v", info)
	}

	// AVIF with ispe 800x600
	avif := make([]byte, 44)
	binary.BigEndian.PutUint32(avif[0:4], 24)
	copy(avif[4:8], "ftyp")
	copy(avif[8:12], "avif")
	copy(avif[16:20], "mif1")
	copy(avif[20:24], "miaf")
	binary.BigEndian.PutUint32(avif[24:28], 20)
	copy(avif[28:32], "ispe")
	binary.BigEndian.PutUint32(avif[36:40], 800)
	binary.BigEndian.PutUint32(avif[40:44], 600)
	if info := InspectPhoto(avif); !info.Valid || info.MimeType != "image/avif" || info.Width != 800 || info.Height != 600 {
		t.Fatalf("unexpected AVIF info: %+v", info)
	}

	// Reject SVG, HTML, text
	for _, bad := range [][]byte{
		[]byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`),
		[]byte(`<!doctype html><html><body>hi</body></html>`),
		[]byte(`plain text file content`),
	} {
		if info := InspectPhoto(bad); info.Valid {
			t.Fatalf("expected invalid for %q, got %+v", string(bad), info)
		}
	}

	// URL validation
	if got, ok := ValidatePhotoFetchURL("https://cdn.example.com/a.jpg#frag", "hub.example.com"); !ok || got != "https://cdn.example.com/a.jpg" {
		t.Fatalf("expected valid public URL, got %q %v", got, ok)
	}
	for _, badURL := range []string{
		"ftp://cdn.example.com/a.jpg",
		"https://user:pass@cdn.example.com/a.jpg",
		"http://127.0.0.1/a.jpg",
		"http://10.0.0.5/a.jpg",
		"http://169.254.169.254/latest/meta-data",
		"http://[fd00::1]/a.jpg",
		"http://printer.local/a.jpg",
		"http://api.internal/a.jpg",
		"https://hub.example.com/self.jpg",
	} {
		if _, ok := ValidatePhotoFetchURL(badURL, "hub.example.com"); ok {
			t.Fatalf("expected URL rejected: %s", badURL)
		}
	}
}
