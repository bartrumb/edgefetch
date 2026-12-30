// Package weburl parses addresses the way a browser does: `new URL(raw, base)` and the form it prints.
package weburl

import (
	"net/url"
	"strings"
)

// Parse resolves raw against base and returns it with a lower-case scheme and host, without the default port, and with
// "/" for an empty path. base may be "".
func Parse(raw, base string) (*url.URL, bool) {
	raw = strings.TrimFunc(raw, func(r rune) bool { return r <= 0x20 })
	raw = strings.NewReplacer("\t", "", "\n", "", "\r", "").Replace(raw)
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
		if (ref.Scheme == "https" && strings.HasSuffix(ref.Host, ":443")) || (ref.Scheme == "http" && strings.HasSuffix(ref.Host, ":80")) {
			ref.Host = ref.Host[:strings.LastIndexByte(ref.Host, ':')]
		} else if strings.HasSuffix(ref.Host, ":") {
			ref.Host = strings.TrimSuffix(ref.Host, ":")
		}
		if ref.Host == "" {
			return nil, false
		}
		if ref.Path == "" {
			ref.Path, ref.RawPath = "/", ""
		}
	}
	return ref, true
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
