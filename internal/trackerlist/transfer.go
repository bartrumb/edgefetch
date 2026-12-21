package trackerlist

import (
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/url"
	"slices"
	"strings"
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

// ReadStored splits a persisted newline-delimited host list and verifies its count is within [MinHosts, MaxHosts].
func ReadStored(raw string) ([]string, error) {
	lines := strings.Split(strings.TrimSpace(raw), "\n")
	hosts := make([]string, 0, len(lines))
	for _, line := range lines {
		if h := strings.TrimSpace(line); h != "" {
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
