package websearch

import (
	"encoding/binary"
	"encoding/json"
	"strings"
	"testing"
)

// jpegWithMetadata is a JPEG whose frame header comes after metadataBytes of APP1 segments, as cameras and image
// editors write them.
func jpegWithMetadata(metadataBytes, width, height int) []byte {
	out := []byte{0xff, 0xd8}
	for left := metadataBytes; left > 0; {
		n := min(left, 0xfffd)
		out = append(out, 0xff, 0xe1, byte((n+2)>>8), byte(n+2))
		out = append(out, make([]byte, n)...)
		left -= n
	}
	sof := []byte{0xff, 0xc0, 0, 17, 8, 0, 0, 0, 0, 3, 1, 0x22, 0, 2, 0x11, 1, 3, 0x11, 1}
	binary.BigEndian.PutUint16(sof[5:7], uint16(height))
	binary.BigEndian.PutUint16(sof[7:9], uint16(width))
	return append(append(out, sof...), 0xff, 0xda, 0, 2, 0xff, 0xd9)
}

func TestInspectPhotoAsksForMoreOfAJPEGWithLongMetadata(t *testing.T) {
	photo := jpegWithMetadata(200<<10, 768, 512)
	for _, n := range []int{16, 4 << 10, PhotoSniffBytes, 200 << 10} {
		if got := InspectPhoto(photo[:n]); got.Valid || !got.More {
			t.Errorf("first %d bytes: got %+v, want a request for more", n, got)
		}
	}
	if got := InspectPhoto(photo); !got.Valid || got.More || got.Width != 768 || got.Height != 512 || got.MimeType != "image/jpeg" {
		t.Errorf("whole file: got %+v", got)
	}
	// Bytes that cannot become a JPEG are refused at once, whatever their length.
	for _, bad := range [][]byte{
		append([]byte{0xff, 0xd8, 0xff, 0xe1, 0, 1}, make([]byte, 64)...),                   // a segment shorter than its own length field
		append([]byte{0xff, 0xd8, 0xff, 0xe0, 0, 4, 0, 0, 0x3c, 0x68}, make([]byte, 64)...), // text where a marker belongs
		append([]byte{0xff, 0xd8, 0xff, 0xda, 0, 2}, make([]byte, 64)...),                   // picture data before any frame header
	} {
		if got := InspectPhoto(bad); got.Valid || got.More {
			t.Errorf("% x...: got %+v, want a refusal", bad[:8], got)
		}
	}
}

func TestPhotoCallAsksOnlyForChangedBytes(t *testing.T) {
	first, _ := json.Marshal(PhotoCall(PhotoAsk{URL: "https://cdn.example.com/a.jpg", MaxSeconds: 30}))
	want := `{"maxSeconds":8,"options":{"includeBody":true,"maxBytes":8388608,"pauseMs":1000,"respectRobots":true,"retries":0,"timeoutMs":5000},` +
		`"requests":[{"accept":"image/avif,image/webp,image/png,image/jpeg,image/gif,*/*;q=0.5","id":"photo-1","kind":"binary","url":"https://cdn.example.com/a.jpg"}]}`
	if string(first) != want {
		t.Errorf("got  %s\nwant %s", first, want)
	}
	again, _ := json.Marshal(PhotoCall(PhotoAsk{URL: "https://cdn.example.com/a.jpg", ETag: `"v1"`, LastModified: "Mon, 01 Jan 2024 00:00:00 GMT"}))
	for _, part := range []string{`"ifNoneMatch":"\"v1\""`, `"ifModifiedSince":"Mon, 01 Jan 2024 00:00:00 GMT"`, `"maxSeconds":1`} {
		if !strings.Contains(string(again), part) {
			t.Errorf("%s lacks %s", again, part)
		}
	}
}

func TestReadPhotoReply(t *testing.T) {
	sha := strings.Repeat("ab", 32)
	stored := `"artifact":{"blobSha256":"` + strings.Repeat("cd", 32) + `","contentSha256":"` + sha + `","contentBytes":1234}`
	for _, tc := range []struct {
		name, result string
		want         PhotoReply
	}{
		{"uploaded", `{"status":200,"outcome":"ok","contentType":"image/png","etag":" \"v2\" ",` + stored + `}`,
			PhotoReply{State: "stored", ContentSHA256: sha, ContentBytes: 1234, ContentType: "image/png", ETag: `"v2"`}},
		{"unchanged", `{"status":304,"outcome":"ok","etag":"\"v1\""}`, PhotoReply{State: "not_modified", ETag: `"v1"`}},
		{"the node refuses the request", `{"status":0,"outcome":"error","problem":"bad_kind: request 0: accept is not allowed"}`, PhotoReply{State: "skip", Reason: "node_refused"}},
		{"robots.txt", `{"status":0,"outcome":"error","problem":"robots.txt disallowed /a.jpg"}`, PhotoReply{State: "skip", Reason: "robots_disallowed"}},
		{"Content-Signal", `{"status":0,"outcome":"error","problem":"disallowed by /robots.txt Content-Signal: ai-input=no"}`, PhotoReply{State: "skip", Reason: "robots_disallowed"}},
		{"over the size limit", `{"status":200,"outcome":"too_large","problem":"body over 8388608 bytes"}`, PhotoReply{State: "skip", Reason: "too_large"}},
		{"cut short", `{"status":200,"outcome":"ok","truncated":true,` + stored + `}`, PhotoReply{State: "skip", Reason: "too_large", ContentSHA256: sha}},
		{"an error page with a picture", `{"status":404,"outcome":"not_found","contentType":"image/png",` + stored + `}`, PhotoReply{State: "skip", Reason: "http_error", ContentSHA256: sha}},
		{"429", `{"status":429,"outcome":"rate_limited"}`, PhotoReply{State: "skip", Reason: "rate_limited"}},
		{"403", `{"status":403,"outcome":"stop"}`, PhotoReply{State: "skip", Reason: "http_error"}},
		{"404", `{"status":404,"outcome":"not_found"}`, PhotoReply{State: "skip", Reason: "http_error"}},
		{"slow", `{"status":0,"outcome":"error","problem":"context deadline exceeded"}`, PhotoReply{State: "skip", Reason: "timeout"}},
		{"no connection", `{"status":0,"outcome":"error","problem":"dial tcp: connection refused"}`, PhotoReply{State: "skip", Reason: "fetch_error"}},
		{"private address", `{"status":0,"outcome":"blocked_ssrf","problem":"blocked by SSRF policy: non-public target address"}`, PhotoReply{State: "skip", Reason: "invalid_url"}},
		{"upload failed", `{"status":200,"outcome":"ok","bodyOmitted":true,"artifactError":"artifact upload: HTTP 422"}`, PhotoReply{State: "skip", Reason: "storage_error"}},
		{"upload that is no picture", `{"status":200,"outcome":"ok","bodyOmitted":true,"artifactError":"HTTP 422: {\"error\":\"not_image\"}"}`, PhotoReply{State: "skip", Reason: "not_image"}},
		{"bytes in the reply", `{"status":200,"outcome":"ok","body":"iVBORw0KGgo=","bodyEncoding":"base64"}`, PhotoReply{State: "skip", Reason: "node_cannot_upload"}},
		{"a page that starts like a picture", `{"status":200,"outcome":"ok","contentType":"text/html; charset=utf-8",` + stored + `}`, PhotoReply{State: "skip", Reason: "not_image", ContentSHA256: sha}},
		{"nothing", `{"status":200,"outcome":"ok"}`, PhotoReply{State: "skip", Reason: "empty_body"}},
		{"no hash", `{"status":200,"outcome":"ok","artifact":{"contentSha256":"abc","contentBytes":5}}`, PhotoReply{State: "skip", Reason: "storage_error"}},
	} {
		var result PhotoNodeResult
		if err := json.Unmarshal([]byte(tc.result), &result); err != nil {
			t.Fatal(err)
		}
		if got := ReadPhotoReply(result); got != tc.want {
			t.Errorf("%s: got %+v, want %+v", tc.name, got, tc.want)
		}
	}
}
