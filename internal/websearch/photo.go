package websearch

import (
	"bytes"
	"encoding/binary"
	"net/url"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/publichost"
)

// PhotoInfo describes the sniffed format and pixel dimensions of a supported raster image header.
type PhotoInfo struct {
	Valid    bool   `json:"valid"`
	MimeType string `json:"mimeType,omitempty"`
	Format   string `json:"format,omitempty"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
}

var (
	pngMagic  = []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a}
	jpegMagic = []byte{0xff, 0xd8, 0xff}
	gif87a    = []byte("GIF87a")
	gif89a    = []byte("GIF89a")
	riffMagic = []byte("RIFF")
	webpMagic = []byte("WEBP")
	ftypMagic = []byte("ftyp")
	ispeMagic = []byte("ispe")
)

// InspectPhoto checks magic bytes strictly for PNG, JPEG, GIF, WebP, and AVIF and extracts pixel dimensions when present.
func InspectPhoto(head []byte) PhotoInfo {
	if len(head) < 6 {
		return PhotoInfo{}
	}
	switch {
	case len(head) >= 8 && bytes.Equal(head[:8], pngMagic):
		info := PhotoInfo{Valid: true, MimeType: "image/png", Format: "png"}
		if len(head) >= 24 && string(head[12:16]) == "IHDR" {
			w := int(binary.BigEndian.Uint32(head[16:20]))
			h := int(binary.BigEndian.Uint32(head[20:24]))
			if validPhotoDim(w) && validPhotoDim(h) {
				info.Width, info.Height = w, h
			}
		}
		return info

	case bytes.Equal(head[:3], jpegMagic):
		info := PhotoInfo{Valid: true, MimeType: "image/jpeg", Format: "jpeg"}
		if w, h := parseJPEGDims(head); validPhotoDim(w) && validPhotoDim(h) {
			info.Width, info.Height = w, h
		}
		return info

	case bytes.Equal(head[:6], gif87a) || bytes.Equal(head[:6], gif89a):
		info := PhotoInfo{Valid: true, MimeType: "image/gif", Format: "gif"}
		if len(head) >= 10 {
			w := int(binary.LittleEndian.Uint16(head[6:8]))
			h := int(binary.LittleEndian.Uint16(head[8:10]))
			if validPhotoDim(w) && validPhotoDim(h) {
				info.Width, info.Height = w, h
			}
		}
		return info

	case len(head) >= 12 && bytes.Equal(head[:4], riffMagic) && bytes.Equal(head[8:12], webpMagic):
		info := PhotoInfo{Valid: true, MimeType: "image/webp", Format: "webp"}
		if w, h := parseWebPDims(head); validPhotoDim(w) && validPhotoDim(h) {
			info.Width, info.Height = w, h
		}
		return info

	case isAVIFHeader(head):
		info := PhotoInfo{Valid: true, MimeType: "image/avif", Format: "avif"}
		if w, h := parseAVIFDims(head); validPhotoDim(w) && validPhotoDim(h) {
			info.Width, info.Height = w, h
		}
		return info
	}
	return PhotoInfo{}
}

func validPhotoDim(n int) bool { return n >= 1 && n <= maxImageDimension }

func parseJPEGDims(data []byte) (w, h int) {
	i := 2
	for i+1 < len(data) {
		if data[i] != 0xff {
			return 0, 0
		}
		for i < len(data) && data[i] == 0xff {
			i++
		}
		if i >= len(data) {
			return 0, 0
		}
		marker := data[i]
		i++
		if marker == 0x00 || marker == 0x01 || (marker >= 0xd0 && marker <= 0xd8) {
			continue
		}
		if marker == 0xd9 || marker == 0xda {
			return 0, 0
		}
		if i+2 > len(data) {
			return 0, 0
		}
		segLen := int(binary.BigEndian.Uint16(data[i : i+2]))
		if segLen < 2 {
			return 0, 0
		}
		if isJPEGSOFMarker(marker) {
			if i+7 > len(data) || segLen < 7 {
				return 0, 0
			}
			h = int(binary.BigEndian.Uint16(data[i+3 : i+5]))
			w = int(binary.BigEndian.Uint16(data[i+5 : i+7]))
			return w, h
		}
		if i+segLen > len(data) {
			return 0, 0
		}
		i += segLen
	}
	return 0, 0
}

func isJPEGSOFMarker(m byte) bool {
	switch m {
	case 0xc0, 0xc1, 0xc2, 0xc3, 0xc5, 0xc6, 0xc7, 0xc9, 0xca, 0xcb, 0xcd, 0xce, 0xcf:
		return true
	}
	return false
}

func parseWebPDims(data []byte) (w, h int) {
	if len(data) < 20 {
		return 0, 0
	}
	chunk := string(data[12:16])
	switch chunk {
	case "VP8 ":
		if len(data) >= 30 && data[23] == 0x9d && data[24] == 0x01 && data[25] == 0x2a {
			w = int(binary.LittleEndian.Uint16(data[26:28]) & 0x3fff)
			h = int(binary.LittleEndian.Uint16(data[28:30]) & 0x3fff)
			return w, h
		}
	case "VP8L":
		if len(data) >= 25 && data[20] == 0x2f {
			bits := binary.LittleEndian.Uint32(data[21:25])
			w = int(bits&0x3fff) + 1
			h = int((bits>>14)&0x3fff) + 1
			return w, h
		}
	case "VP8X":
		if len(data) >= 30 {
			w = int(data[24]) | int(data[25])<<8 | int(data[26])<<16
			h = int(data[27]) | int(data[28])<<8 | int(data[29])<<16
			return w + 1, h + 1
		}
	}
	return 0, 0
}

func isAVIFBrand(b []byte) bool {
	if len(b) < 4 {
		return false
	}
	switch string(b[:4]) {
	case "avif", "avis", "mif1", "msf1":
		return true
	}
	return false
}

func isAVIFHeader(head []byte) bool {
	if len(head) < 12 || !bytes.Equal(head[4:8], ftypMagic) {
		return false
	}
	boxSize := int(binary.BigEndian.Uint32(head[0:4]))
	if boxSize < 16 {
		boxSize = len(head)
	}
	limit := min(boxSize, len(head))
	if isAVIFBrand(head[8:12]) {
		return true
	}
	for off := 16; off+4 <= limit; off += 4 {
		if isAVIFBrand(head[off : off+4]) {
			return true
		}
	}
	return false
}

func parseAVIFDims(head []byte) (w, h int) {
	// Scan bounded header slice for an ISO BMFF `ispe` box: [size:4][ispe:4][version/flags:4][width:4][height:4].
	pos := 0
	for pos < len(head) {
		idx := bytes.Index(head[pos:], ispeMagic)
		if idx < 0 {
			return 0, 0
		}
		at := pos + idx
		if at >= 4 && at+16 <= len(head) {
			boxSize := binary.BigEndian.Uint32(head[at-4 : at])
			if boxSize == 20 {
				candW := uint64(binary.BigEndian.Uint32(head[at+8 : at+12]))
				candH := uint64(binary.BigEndian.Uint32(head[at+12 : at+16]))
				if candW >= 1 && candW <= maxImageDimension && candH >= 1 && candH <= maxImageDimension {
					return int(candW), int(candH)
				}
			}
		}
		pos = at + len(ispeMagic)
	}
	return 0, 0
}

// ValidatePhotoFetchURL checks that rawURL is an http or https URL without credentials targeting a public DNS host
// that differs from selfHost. It returns the normalized URL (without fragment) and true when accepted.
func ValidatePhotoFetchURL(rawURL, selfHost string) (string, bool) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "", false
	}
	u, err := url.Parse(trimmed)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Hostname() == "" {
		return "", false
	}
	u.Fragment, u.RawFragment = "", ""
	host := publichost.Canonical(u.Hostname())
	if reason, _ := publichost.Check(host, selfHost); reason != "" {
		return "", false
	}
	return u.String(), true
}
