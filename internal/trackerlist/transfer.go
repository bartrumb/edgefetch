package trackerlist

import (
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/url"
	"slices"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/artifactset"
)

const (
	// maxRedirects bounds the redirects that a download of the list follows.
	maxRedirects = 2
	// maxSingleFrame is the size from which the packed list goes to a node in parts of frameChunk: a node accepts
	// messages of at most 1 MiB.
	maxSingleFrame = 700_000
	frameChunk     = 450_000
)

// Answer is a response to a request for the list.
type Answer struct {
	Asked       string `json:"asked"`
	Redirects   int    `json:"redirects"` // followed so far
	Status      int    `json:"status"`
	Location    string `json:"location"`
	ContentType string `json:"contentType"`
	HasCached   bool   `json:"hasCached,omitempty"`
}

// Check evaluates an HTTP response including HTTP 304 Not Modified rules.
func (a Answer) Check() (next string, notModified bool, err error) {
	if a.Status == 304 {
		if a.HasCached {
			return "", true, nil
		}
		return "", false, errors.New("unexpected_304_without_cached_list")
	}
	next, err = a.Next()
	return next, false, err
}

// Next returns the address to ask next, or "" when the answer has the list. A redirect must stay on the same site.
func (a Answer) Next() (string, error) {
	if slices.Contains([]int{301, 302, 303, 307, 308}, a.Status) {
		location := strings.TrimSpace(a.Location)
		if location == "" {
			return "", fmt.Errorf("redirect HTTP %d missing location", a.Status)
		}
		if a.Redirects >= maxRedirects {
			return "", errors.New("too many redirects")
		}
		from, err := url.Parse(a.Asked)
		if err != nil || from.Scheme == "" || from.Host == "" {
			return "", errors.New("invalid source URL")
		}
		to, err := from.Parse(location)
		if err != nil || to.User != nil {
			return "", errors.New("invalid redirect location URL")
		}
		if to.Scheme != from.Scheme || !strings.EqualFold(to.Host, from.Host) {
			return "", fmt.Errorf("disallowed redirect host or scheme (%s://%s)", to.Scheme, to.Host)
		}
		return to.String(), nil
	}
	if a.Status != 200 {
		return "", fmt.Errorf("unexpected HTTP status %d", a.Status)
	}
	mediaType, _, err := mime.ParseMediaType(a.ContentType)
	if err != nil || !strings.EqualFold(mediaType, "text/plain") {
		return "", fmt.Errorf("invalid content-type %q (expected text/plain)", strings.TrimSpace(a.ContentType))
	}
	return "", nil
}

// ReadStored splits a persisted newline-delimited host list and verifies its byte size and host count are bounded.
func ReadStored(raw string) ([]string, error) {
	if len(raw) > MaxBytes {
		return nil, fmt.Errorf("stored host list exceeds maximum size (%d > %d bytes)", len(raw), MaxBytes)
	}
	hosts := make([]string, 0, min(MaxHosts, 1024))
	for line := range strings.Lines(raw) {
		if h := strings.TrimSpace(line); h != "" {
			if len(hosts) >= MaxHosts {
				return nil, fmt.Errorf("stored host count exceeds maximum %d", MaxHosts)
			}
			hosts = append(hosts, h)
		}
	}
	if len(hosts) < MinHosts || len(hosts) > MaxHosts {
		return nil, fmt.Errorf("stored host count %d outside [%d, %d]", len(hosts), MinHosts, MaxHosts)
	}
	return hosts, nil
}

// Packed is a list as a hub keeps it and sends it to the nodes.
type Packed struct {
	Version   string `json:"version"`
	SHA256    string `json:"sha256"` // of the hosts, one per line
	HostCount int    `json:"hostCount"`
	FetchedAt int64  `json:"fetchedAt"`
	Hosts     string `json:"hostsGzipB64"`
}

// Frames returns the messages that bring the list to a node.
func (p Packed) Frames() []string {
	if p.Version == "" || p.Hosts == "" {
		return []string{}
	}
	if len(p.Hosts) <= maxSingleFrame {
		return []string{frame(struct {
			Type string `json:"type"`
			Packed
		}{"tracker_list", p})}
	}
	var frames []string
	total := (len(p.Hosts) + frameChunk - 1) / frameChunk
	for i := range total {
		frames = append(frames, frame(map[string]any{
			"type": "tracker_list_chunk", "version": p.Version, "sha256": p.SHA256, "hostCount": p.HostCount, "fetchedAt": p.FetchedAt,
			"chunkIndex": i, "totalChunks": total, "data": p.Hosts[i*frameChunk : min(len(p.Hosts), (i+1)*frameChunk)],
		}))
	}
	return frames
}

func frame(message any) string {
	b, _ := json.Marshal(message) // text and numbers only
	return string(b)
}

// StoredMeta is the persisted R2 metadata document for the cached EasyPrivacy host list.
type StoredMeta struct {
	Version            string  `json:"version"`
	LastModified       *string `json:"lastModified"`
	ETag               *string `json:"etag"`
	FetchedAt          int64   `json:"fetchedAt"`
	HostCount          int     `json:"hostCount"`
	RawParsedHostCount int     `json:"rawParsedHostCount"`
	SHA256             string  `json:"sha256"`
	SourceURL          string  `json:"sourceUrl"`
	LicenseURL         string  `json:"licenseUrl"`
}

// ValidateStoredMeta checks persisted R2 metadata and host text against the WebCrypto SHA-256 digest.
func ValidateStoredMeta(rawMetaJSON, actualSHA256, rawHosts string) (StoredMeta, error) {
	var meta StoredMeta
	if err := json.Unmarshal([]byte(rawMetaJSON), &meta); err != nil {
		return StoredMeta{}, errors.New("invalid stored tracker metadata JSON")
	}
	metaSHA := strings.ToLower(strings.TrimSpace(meta.SHA256))
	if meta.Version == "" || !artifactset.IsSHA256(metaSHA) {
		return StoredMeta{}, errors.New("invalid stored tracker metadata fields")
	}
	normSHA := strings.ToLower(strings.TrimSpace(actualSHA256))
	if !artifactset.IsSHA256(normSHA) || normSHA != metaSHA {
		return StoredMeta{}, errors.New("stored tracker list sha256 mismatch")
	}
	hosts, err := ReadStored(rawHosts)
	if err != nil {
		return StoredMeta{}, err
	}
	meta.HostCount = len(hosts)
	meta.SHA256 = normSHA
	meta.SourceURL = SourceURL
	meta.LicenseURL = LicenseURL
	return meta, nil
}

// PollDue reports whether enough time has passed since lastAttemptAt to poll EasyPrivacy again.
func PollDue(lastAttemptAt, nowMs int64) bool {
	return lastAttemptAt <= 0 || nowMs-lastAttemptAt >= MinPollIntervalMs
}

// FinalizeMeta builds the canonical StoredMeta for a freshly downloaded list and reports whether it changed.
func FinalizeMeta(version, headerLastMod, listLastMod, etag, sha256Hex string, fetchedAt int64, hostCount, rawParsedHostCount int, prevVersion, prevSHA256 string) (StoredMeta, bool) {
	var lastModPtr *string
	if v := strings.TrimSpace(headerLastMod); v != "" {
		lastModPtr = &v
	} else if v := strings.TrimSpace(listLastMod); v != "" {
		lastModPtr = &v
	}
	var etagPtr *string
	if v := strings.TrimSpace(etag); v != "" {
		etagPtr = &v
	}
	normSHA := strings.ToLower(strings.TrimSpace(sha256Hex))
	meta := StoredMeta{
		Version:            version,
		LastModified:       lastModPtr,
		ETag:               etagPtr,
		FetchedAt:          fetchedAt,
		HostCount:          hostCount,
		RawParsedHostCount: rawParsedHostCount,
		SHA256:             normSHA,
		SourceURL:          SourceURL,
		LicenseURL:         LicenseURL,
	}
	updated := prevVersion != meta.Version || !strings.EqualFold(prevSHA256, meta.SHA256)
	return meta, updated
}
