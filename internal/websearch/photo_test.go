package websearch

import (
	"encoding/binary"
	"testing"
)

func TestValidatePhotoFetchURLRequiresHTTPS443AndExcludesSelfSubdomains(t *testing.T) {
	cases := []struct {
		url      string
		selfHost string
		wantOK   bool
	}{
		{"https://cdn.example.com/photo.png", "hub.example.org", true},
		{"https://cdn.example.com:443/photo.png", "hub.example.org", true},
		{"http://cdn.example.com/photo.png", "hub.example.org", false},
		{"https://cdn.example.com:8443/photo.png", "hub.example.org", false},
		{"http://cdn.example.com:22/photo.png", "hub.example.org", false},
		{"https://hub.example.org/self.png", "hub.example.org", false},
		{"https://sub.hub.example.org/self.png", "hub.example.org", false},
		{"https://user:pass@cdn.example.com/a.png", "hub.example.org", false},
		{"https://127.0.0.1/a.png", "hub.example.org", false},
	}
	for _, tc := range cases {
		_, ok := ValidatePhotoFetchURL(tc.url, tc.selfHost)
		if ok != tc.wantOK {
			t.Fatalf("ValidatePhotoFetchURL(%q, %q) = %v, want %v", tc.url, tc.selfHost, ok, tc.wantOK)
		}
	}
}

func TestInspectPhotoResponseRejectsMalformedAndMislabelledHeaders(t *testing.T) {
	// Structural valid PNG
	png := make([]byte, 29)
	copy(png[:8], []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a})
	binary.BigEndian.PutUint32(png[8:12], 13)
	copy(png[12:16], "IHDR")
	binary.BigEndian.PutUint32(png[16:20], 10)
	binary.BigEndian.PutUint32(png[20:24], 10)
	if info := InspectPhotoResponse(png, "image/png"); !info.Valid || info.Format != "png" {
		t.Fatalf("expected valid PNG, got %+v", info)
	}
	if info := InspectPhotoResponse(png, "text/html; charset=utf-8"); info.Valid {
		t.Fatalf("expected text/html Content-Type rejected, got %+v", info)
	}

	// Reject magic-only or HTML-appended payloads.
	bad := [][]byte{
		[]byte("GIF89a"),
		[]byte("GIF89a<html><script>x</script></html>"),
		append([]byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a}, []byte("<html>not png</html>")...),
		append([]byte{0xff, 0xd8, 0xff}, []byte("<html>not jpeg</html>")...),
		[]byte("RIFF\x10\x00\x00\x00WEBP<html>not webp</html>"),
		{0, 0, 0, 20, 'f', 't', 'y', 'p', 'h', 'e', 'i', 'c', 0, 0, 0, 0, 'm', 'i', 'f', '1'},
		append([]byte{0xff, 0xff, 0xff, 0xf0, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm', 0, 0, 0, 0}, []byte("avif")...),
	}
	for i, b := range bad {
		if info := InspectPhotoResponse(b, "image/png"); info.Valid {
			t.Fatalf("case %d: expected invalid photo header, got %+v", i, info)
		}
	}

	// Accept miaf+avif within valid ftyp box.
	miafAvif := []byte{
		0, 0, 0, 24, 'f', 't', 'y', 'p', 'm', 'i', 'a', 'f', 0, 0, 0, 0, 'm', 'i', 'f', '1', 'a', 'v', 'i', 'f',
	}
	if info := InspectPhotoResponse(miafAvif, "image/avif"); !info.Valid || info.MimeType != "image/avif" {
		t.Fatalf("expected valid miaf+avif, got %+v", info)
	}
}

func TestFuseExcludesImageURLDomains(t *testing.T) {
	lists := []List{{
		Provider: "serper-images",
		Items: []Item{
			{URL: "https://allowed.example/page", ImageURL: "https://blocked.example/img.png", Title: "Blocked Img"},
			{URL: "https://allowed.example/ok", ImageURL: "https://cdn.example/ok.png", Title: "Allowed Img"},
		},
	}}
	out := Fuse(FuseInput{
		Lists:      lists,
		SearchType: "images",
		Filters:    Filters{ExcludeDomains: []string{"blocked.example"}},
	})
	if len(out) != 1 || out[0].ImageURL != "https://cdn.example/ok.png" {
		t.Fatalf("expected blocked image domain excluded, got %+v", out)
	}
}
