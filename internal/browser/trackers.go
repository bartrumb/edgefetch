package browser

import (
	"net"
	"net/url"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/politeness"
)

func (s *retainedSession) snapshotBlockedTrackers() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stepBlockedTrackers
}

type trackerSnapshot struct {
	version    string
	hosts      map[string]struct{}
	extraAllow map[string]struct{}
}

// hardcodedNeverBlockHostSuffixes holds bot-challenge/WAF providers and feature-flag/A-B SDK domains
// that must never be blocked during headless Chromium rendering even if present in an upstream filter list.
var hardcodedNeverBlockHostSuffixes = map[string]struct{}{
	// Bot-challenge & WAF hosts
	"challenges.cloudflare.com": {},
	"datadome.co":               {},
	"captcha-delivery.com":      {},
	"perimeterx.net":            {},
	"px-cdn.net":                {},
	"px-cloud.net":              {},
	"pxchk.net":                 {},
	"humansecurity.com":         {},
	"hsprotect.net":             {},
	"akamaihd.net":              {},
	"akamaized.net":             {},
	"akstat.io":                 {},
	"go-mpulse.net":             {},
	"arkoselabs.com":            {},
	"funcaptcha.com":            {},
	"recaptcha.net":             {},
	"google.com":                {},
	"gstatic.com":               {},
	"hcaptcha.com":              {},
	// Feature-flag / A-B SDKs
	"launchdarkly.com":  {},
	"optimizely.com":    {},
	"statsig.com":       {},
	"statsigapi.net":    {},
	"featureassets.org": {},
	"split.io":          {},
	"growthbook.io":     {},
}

func hostMatchesSetLinear(host string, set map[string]struct{}) bool {
	if len(set) == 0 || host == "" {
		return false
	}
	for cur := host; ; {
		if _, ok := set[cur]; ok {
			return true
		}
		dot := strings.IndexByte(cur, '.')
		if dot < 0 {
			return false
		}
		cur = cur[dot+1:]
	}
}

func isSameOrSubdomainOrParentHost(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	if len(a) > len(b) && a[len(a)-len(b)-1] == '.' && strings.HasSuffix(a, b) {
		return true
	}
	if len(b) > len(a) && b[len(b)-len(a)-1] == '.' && strings.HasSuffix(b, a) {
		return true
	}
	return false
}

func canonicalNonIPDotHost(rawHost string) string {
	h := politeness.CanonicalHost(rawHost)
	if h == "" || strings.IndexByte(h, '.') < 0 {
		return ""
	}
	last := h[len(h)-1]
	// Fast path: standard DNS hostnames ending in an ASCII letter (`a..z`) cannot be IPv4 or IPv6 literals.
	if last >= 'a' && last <= 'z' && strings.IndexByte(h, ':') < 0 {
		return h
	}
	if net.ParseIP(h) != nil {
		return ""
	}
	return h
}

func hostFromHTTPURL(rawURL string) string {
	if len(rawURL) < 8 {
		return ""
	}
	// Zero-allocation ASCII fast path for standard `https://host[:port][/...]` and `http://host[:port][/...]` URLs:
	var rest string
	if len(rawURL) >= 8 && strings.EqualFold(rawURL[:8], "https://") {
		rest = rawURL[8:]
	} else if strings.EqualFold(rawURL[:7], "http://") {
		rest = rawURL[7:]
	}
	if rest != "" {
		end := len(rest)
		for i := 0; i < len(rest); i++ {
			c := rest[i]
			if c == '/' || c == '?' || c == '#' {
				end = i
				break
			}
		}
		auth := rest[:end]
		if auth != "" && strings.IndexByte(auth, '@') < 0 && auth[0] != '[' && strings.IndexByte(auth, '%') < 0 {
			hostPart := auth
			if colon := strings.IndexByte(hostPart, ':'); colon >= 0 {
				hostPart = hostPart[:colon]
			}
			isCleanLower := len(hostPart) > 0 && len(hostPart) <= 253 && hostPart[0] != '.' && hostPart[len(hostPart)-1] != '.'
			hasDot := false
			for i := 0; isCleanLower && i < len(hostPart); i++ {
				c := hostPart[i]
				if c == '.' {
					hasDot = true
				} else if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-') {
					isCleanLower = false
				}
			}
			if isCleanLower && hasDot {
				last := hostPart[len(hostPart)-1]
				if last >= 'a' && last <= 'z' {
					return hostPart
				}
				if net.ParseIP(hostPart) == nil {
					return hostPart
				}
				return ""
			}
		}
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if scheme != "https" && scheme != "http" {
		return ""
	}
	return canonicalNonIPDotHost(u.Hostname())
}

// SetTrackerList atomically updates the in-memory EasyPrivacy host set on Renderer.
// Hosts are kept strictly in memory; passing an empty version or empty host list disables blocking.
func (r *Renderer) SetTrackerList(version string, hosts []string, extraNeverBlockHosts ...string) {
	if r == nil {
		return
	}
	ver := strings.TrimSpace(version)
	if ver == "" || len(hosts) == 0 {
		r.trackerSnap.Store(nil)
		return
	}
	var extraAllow map[string]struct{}
	for _, rawAllow := range extraNeverBlockHosts {
		if h := canonicalNonIPDotHost(rawAllow); h != "" {
			if extraAllow == nil {
				extraAllow = make(map[string]struct{}, len(extraNeverBlockHosts))
			}
			extraAllow[h] = struct{}{}
		}
	}
	set := make(map[string]struct{}, len(hosts))
	for _, rawH := range hosts {
		h := canonicalNonIPDotHost(rawH)
		if h == "" {
			continue
		}
		if hostMatchesSetLinear(h, hardcodedNeverBlockHostSuffixes) || hostMatchesSetLinear(h, extraAllow) {
			continue
		}
		if extract.IsPublicOrPrivateSuffix(h) {
			continue
		}
		set[h] = struct{}{}
	}
	if len(set) == 0 {
		r.trackerSnap.Store(nil)
		return
	}
	r.trackerSnap.Store(&trackerSnapshot{
		version:    ver,
		hosts:      set,
		extraAllow: extraAllow,
	})
}

// TrackerListVersion returns the currently loaded in-memory tracker list version (or "" if none is loaded).
func (r *Renderer) TrackerListVersion() string {
	if r == nil {
		return ""
	}
	snap := r.trackerSnap.Load()
	if snap == nil {
		return ""
	}
	return snap.version
}

func (r *Renderer) hasTrackerList() bool {
	if r == nil {
		return false
	}
	snap := r.trackerSnap.Load()
	return snap != nil && len(snap.hosts) > 0
}

func (r *Renderer) shouldBlockTrackerSubresource(rawReqURL, pageDocURL, targetURL string) bool {
	if r == nil {
		return false
	}
	snap := r.trackerSnap.Load()
	if snap == nil || len(snap.hosts) == 0 {
		return false
	}
	reqHost := hostFromHTTPURL(rawReqURL)
	if reqHost == "" {
		return false
	}
	if hostMatchesSetLinear(reqHost, hardcodedNeverBlockHostSuffixes) || hostMatchesSetLinear(reqHost, snap.extraAllow) {
		return false
	}
	if !hostMatchesSetLinear(reqHost, snap.hosts) {
		return false
	}
	pageHost := hostFromHTTPURL(pageDocURL)
	targetHost := hostFromHTTPURL(targetURL)
	if pageHost == "" && targetHost == "" {
		return false
	}
	if isSameOrSubdomainOrParentHost(reqHost, pageHost) || isSameOrSubdomainOrParentHost(reqHost, targetHost) {
		return false
	}
	reqReg, reqOK := extract.LookupKnownRegistrableDomain(reqHost)
	if !reqOK {
		return false
	}
	if pageHost != "" {
		pageReg, pageOK := extract.LookupKnownRegistrableDomain(pageHost)
		if !pageOK || reqReg == pageReg {
			return false
		}
	}
	if targetHost != "" {
		targetReg, targetOK := extract.LookupKnownRegistrableDomain(targetHost)
		if !targetOK || reqReg == targetReg {
			return false
		}
	}
	return true
}
