// Package trackerlist reads EasyPrivacy, the list of tracker hosts that nodes leave out when they render a page. Hubs
// download the list, check it here and pass the hosts on. The list itself is never part of this repository.
package trackerlist

import (
	"errors"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

const (
	SourceURL             = "https://easylist.to/easylist/easyprivacy.txt"
	LicenseURL            = "https://easylist.to/pages/licence.html"
	UserAgent             = "EdgeFetch"
	MinPollIntervalMs     = 6 * 60 * 60_000
	DefaultFetchTimeoutMs = 20_000

	MinBytes = 200 * 1024
	MaxBytes = 10 * 1024 * 1024
	MinHosts = 5_000
	MaxHosts = 200_000

	// maxChange is how much the number of hosts may differ from the last good list.
	maxChange = 0.20
	// maxHeaderLines is how many comment lines may hold the title and the version.
	maxHeaderLines = 30
)

// neverBlock holds bot challenges, feature flags and A/B tests: pages break without them.
var neverBlock = map[string]bool{
	"challenges.cloudflare.com": true, "datadome.co": true, "captcha-delivery.com": true,
	"perimeterx.net": true, "px-cdn.net": true, "px-cloud.net": true, "pxchk.net": true,
	"humansecurity.com": true, "hsprotect.net": true, "akamaihd.net": true, "akamaized.net": true,
	"akstat.io": true, "go-mpulse.net": true, "arkoselabs.com": true, "funcaptcha.com": true,
	"recaptcha.net": true, "google.com": true, "gstatic.com": true, "hcaptcha.com": true,

	"launchdarkly.com": true, "optimizely.com": true, "statsig.com": true, "statsigapi.net": true,
	"featureassets.org": true, "split.io": true, "growthbook.io": true,
}

// Disabled reports that a setting switches the list off.
func Disabled(settings ...string) bool {
	return slices.ContainsFunc(settings, func(setting string) bool {
		switch strings.ToLower(strings.TrimSpace(setting)) {
		case "off", "false", "0", "disabled", "no":
			return true
		}
		return false
	})
}

// List is a checked list.
type List struct {
	Version      string
	LastModified string   // as the file states it
	Hosts        []string // sorted
	ParsedHosts  int      // with the hosts that are never blocked
}

// NeverBlocked reports whether host, or a domain above it, must load even when a list names it.
func NeverBlocked(host string) bool { return Matches(host, neverBlock) }

// Matches reports whether set holds host or a domain above it.
func Matches(host string, set map[string]bool) bool {
	for len(set) > 0 && host != "" {
		if set[host] {
			return true
		}
		_, host, _ = strings.Cut(host, ".")
	}
	return false
}

// Parse checks a downloaded list. previousHosts is the size of the last good list, or 0. ownOrigins are the hub's own
// addresses, as comma-separated origins or host names, which are never blocked.
func Parse(text string, previousHosts int, ownOrigins ...string) (List, error) {
	if len(text) < MinBytes {
		return List{}, fmt.Errorf("list too small (%d < %d bytes)", len(text), MinBytes)
	}
	if len(text) > MaxBytes {
		return List{}, fmt.Errorf("list exceeds maximum size (%d > %d bytes)", len(text), MaxBytes)
	}
	head := strings.ToLower(strings.TrimLeft(text[:512], " \t\r\n"))
	if strings.HasPrefix(head, "<!doctype") || strings.HasPrefix(head, "<html") || strings.HasPrefix(head, "<head") {
		return List{}, errors.New("HTML document received instead of EasyPrivacy text list")
	}

	var list List
	hasTitle := false
	headerLines := 0
	own := ownHosts(ownOrigins)
	blocked := make(map[string]bool, 48_000)
	kept := map[string]bool{}
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if headerLines < maxHeaderLines && (line[0] == '!' || line[0] == '[') {
			headerLines++
			if list.readHeader(line) {
				hasTitle = true
			}
			continue
		}
		host := ruleHost(line)
		switch {
		case host == "":
		case NeverBlocked(host) || Matches(host, own):
			kept[host] = true
		default:
			blocked[host] = true
		}
	}
	if !hasTitle {
		return List{}, errors.New(`missing required "! Title: EasyPrivacy" header`)
	}
	if list.Version == "" {
		return List{}, errors.New(`missing required "! Version:" header`)
	}

	count := len(blocked)
	list.ParsedHosts = count + len(kept)
	if count < MinHosts {
		return List{}, fmt.Errorf("parsed host count (%d) below minimum (%d)", count, MinHosts)
	}
	if list.ParsedHosts > MaxHosts {
		return List{}, fmt.Errorf("parsed host count (%d) exceeds maximum (%d)", list.ParsedHosts, MaxHosts)
	}
	if previousHosts > 0 {
		if change := math.Abs(float64(count-previousHosts)) / float64(previousHosts); change > maxChange {
			return List{}, fmt.Errorf("parsed host count (%d) differs from previous good list (%d) by %.1f%% (> 20%%)", count, previousHosts, change*100)
		}
	}
	list.Hosts = make([]string, 0, count)
	for host := range blocked {
		list.Hosts = append(list.Hosts, host)
	}
	slices.Sort(list.Hosts)
	return list, nil
}

func isVersion(s string) bool {
	return s != "" && len(s) <= 64 && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789._-") == ""
}

// readHeader reads one "! Name: value" line and reports whether it is the title of EasyPrivacy.
func (l *List) readHeader(line string) (isTitle bool) {
	name, value, ok := strings.Cut(strings.TrimPrefix(line, "!"), ":")
	if !ok || line[0] != '!' {
		return false
	}
	value = strings.TrimSpace(value)
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "title":
		return value == "EasyPrivacy" || strings.HasPrefix(value, "EasyPrivacy ")
	case "version":
		if l.Version == "" && isVersion(value) {
			l.Version = value
		}
	case "last modified":
		if l.LastModified == "" && len(value) <= 128 {
			l.LastModified = value
		}
	}
	return false
}

// ruleHost returns the host of a rule that blocks a whole host, such as "||tracker.example^", and "" for other rules.
func ruleHost(line string) string {
	host, ok := strings.CutPrefix(line, "||")
	if !ok {
		return ""
	}
	if host, ok = strings.CutSuffix(host, "^"); !ok {
		return ""
	}
	host = cleanHost(host)
	if host == "" || extract.IsPublicOrPrivateSuffix(host) {
		return ""
	}
	return host
}

// cleanHost returns a DNS name in lower case, or "" for an IP address and anything else that is not one.
func cleanHost(raw string) string {
	host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(raw)), ".")
	if len(host) > 253 || !strings.Contains(host, ".") {
		return ""
	}
	label := ""
	for label = range strings.SplitSeq(host, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return ""
		}
		for i := 0; i < len(label); i++ {
			if c := label[i]; (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
				return ""
			}
		}
	}
	if strings.Trim(label, "0123456789") == "" {
		return ""
	}
	return host
}

func ownHosts(origins []string) map[string]bool {
	hosts := map[string]bool{}
	for origin := range strings.SplitSeq(strings.Join(origins, ","), ",") {
		origin = strings.TrimSpace(origin)
		if u, err := url.Parse(origin); err == nil && u.Hostname() != "" {
			origin = u.Hostname()
		} else {
			origin, _, _ = strings.Cut(origin, ":")
		}
		if host := cleanHost(origin); host != "" {
			hosts[host] = true
		}
	}
	return hosts
}
