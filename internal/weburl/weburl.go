// Package weburl parses addresses the way a browser does: `new URL(raw, base)` and the form it prints.
package weburl

import (
	"net/url"
	"strconv"
	"strings"
)

// Parse resolves raw against base and returns it with a lower-case scheme and host, without the default port, and with
// "/" for an empty path. base may be "".
func Parse(raw, base string) (*url.URL, bool) {
	raw = strings.TrimFunc(raw, func(r rune) bool { return r <= 0x20 })
	raw = strings.NewReplacer("\t", "", "\n", "", "\r", "").Replace(raw)
	if strings.ContainsFunc(raw, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return nil, false
	}
	ref, err := url.Parse(raw)
	if err != nil {
		return nil, false
	}
	if !ref.IsAbs() {
		if base == "" {
			return nil, false
		}
		b, ok := Parse(base, "")
		if !ok {
			return nil, false
		}
		ref = b.ResolveReference(ref)
	}
	ref.Scheme = strings.ToLower(ref.Scheme)
	if ref.Scheme == "http" || ref.Scheme == "https" {
		if ref.Host == "" || ref.Opaque != "" {
			return nil, false
		}
		ref.Host = strings.ToLower(ref.Host)
		hostPart, portPart, hasPort := splitHostPortRaw(ref.Host)
		if hostPart == "" {
			return nil, false
		}
		if hasPort {
			if portPart == "" {
				ref.Host = hostPart
			} else {
				portNum, ok := parseValidPort(portPart)
				if !ok {
					return nil, false
				}
				if (ref.Scheme == "https" && portNum == 443) || (ref.Scheme == "http" && portNum == 80) {
					ref.Host = hostPart
				} else {
					ref.Host = hostPart + ":" + strconv.Itoa(portNum)
				}
			}
		}
		if ref.Host == "" || ref.Hostname() == "" {
			return nil, false
		}
		if ref.Path == "" {
			ref.Path, ref.RawPath = "/", ""
		}
	}
	return ref, true
}

func splitHostPortRaw(host string) (hostPart, portPart string, hasPort bool) {
	if strings.HasPrefix(host, "[") {
		end := strings.IndexByte(host, ']')
		if end < 0 {
			return "", "", false
		}
		rest := host[end+1:]
		if rest == "" {
			return host, "", false
		}
		if rest[0] != ':' {
			return "", "", false
		}
		return host[:end+1], rest[1:], true
	}
	colon := strings.LastIndexByte(host, ':')
	if colon < 0 {
		return host, "", false
	}
	// Multiple colons outside brackets are malformed.
	if strings.IndexByte(host, ':') != colon {
		return "", "", false
	}
	return host[:colon], host[colon+1:], true
}

func parseValidPort(port string) (int, bool) {
	if len(port) == 0 || len(port) > 5 {
		return 0, false
	}
	for i := 0; i < len(port); i++ {
		if port[i] < '0' || port[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return 0, false
	}
	return n, true
}

// Path is the path of u as it is written in the address.
func Path(u *url.URL) string {
	if p := u.EscapedPath(); p != "" {
		return p
	}
	return "/"
}

// ClearFragment removes the part after "#".
func ClearFragment(u *url.URL) { u.Fragment, u.RawFragment = "", "" }
