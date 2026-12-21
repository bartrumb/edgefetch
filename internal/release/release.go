// Package release holds what the CLI and both hubs must agree on about EdgeFetch releases: the signing key, how
// versions compare, and when a hub or one of its nodes is out of date.
package release

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/errorreport"
)

const (
	// Repo is the GitHub repository that publishes the releases.
	Repo = "bartrumb/edgefetch"
	// LatestURL is GitHub's answer about the newest release.
	LatestURL = "https://api.github.com/repos/" + Repo + "/releases/latest"
	// SigningKeySPKI is the Ed25519 public key that signs checksums.txt, as base64 SPKI.
	SigningKeySPKI = "MCowBQYDK2VwAyEAv8+ZT9d/404KI0pY1PILOVBzsUvTHWaL0aLghciWy90=" // gitleaks:allow
	// SigningKeyPEM is the same key in the form of keys/release-signing-pub.pem.
	SigningKeyPEM = "-----BEGIN PUBLIC KEY-----\n" + SigningKeySPKI + "\n-----END PUBLIC KEY-----"

	releasePages = "https://github.com/" + Repo + "/releases/"
	keepFor      = time.Hour
	// A failed look-up is retried sooner, but not on every poll of the dashboard.
	retryAfter = 5 * time.Minute
)

var (
	tagPattern = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`^v([0-9]+)\.([0-9]+)\.([0-9]+)(?:-([0-9A-Za-z._-]+))?$`)
	})
	buildPattern = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[0-9A-Za-z_-]+(?:\.[0-9A-Za-z_-]+)*$`) })
)

// NormalizeTag reads "1.2.3", "v1.2.3-rc.1" or "1.2.3+build" and returns the tag ("v1.2.3") and the bare version.
func NormalizeTag(raw string) (tag, version string, err error) {
	clean, build, hasBuild := strings.Cut(strings.TrimSpace(raw), "+")
	tag = "v" + strings.TrimPrefix(clean, "v")
	if (hasBuild && !buildPattern().MatchString(build)) || !tagPattern().MatchString(tag) {
		return "", "", fmt.Errorf("invalid semantic version tag %q", raw)
	}
	return tag, tag[1:], nil
}

// Compare orders two versions as SemVer 2.0 does, build metadata aside.
func Compare(a, b string) (int, error) {
	tagA, _, err := NormalizeTag(a)
	if err != nil {
		return 0, err
	}
	tagB, _, err := NormalizeTag(b)
	if err != nil {
		return 0, err
	}
	partsA, partsB := tagPattern().FindStringSubmatch(tagA), tagPattern().FindStringSubmatch(tagB)
	for i := 1; i <= 3; i++ {
		numA, errA := strconv.ParseUint(partsA[i], 10, 64)
		numB, errB := strconv.ParseUint(partsB[i], 10, 64)
		if errA != nil || errB != nil {
			return 0, fmt.Errorf("numeric overflow in semantic version (%q vs %q)", a, b)
		}
		if numA != numB {
			return cmp.Compare(numA, numB), nil
		}
	}
	return comparePrerelease(partsA[4], partsB[4]), nil
}

// Newer reports whether a is a later version than b. A version that cannot be read is never newer, nor older.
func Newer(a, b string) bool {
	order, err := Compare(a, b)
	return err == nil && order > 0
}

// AtLeast reports whether version is readable and not older than minimum.
func AtLeast(version, minimum string) bool {
	order, err := Compare(version, minimum)
	return err == nil && order >= 0
}

func comparePrerelease(a, b string) int {
	if a == "" || b == "" { // a release comes after its own pre-releases
		return cmp.Compare(len(b), len(a))
	}
	return slices.CompareFunc(strings.Split(a, "."), strings.Split(b, "."), func(x, y string) int {
		numX, numY := isDigits(x), isDigits(y)
		switch {
		case numX && numY:
			x, y = strings.TrimLeft(x, "0"), strings.TrimLeft(y, "0")
			return cmp.Or(cmp.Compare(len(x), len(y)), strings.Compare(x, y))
		case numX: // numbers come before words
			return -1
		case numY:
			return 1
		default:
			return strings.Compare(x, y)
		}
	})
}

func isDigits(s string) bool {
	return s != "" && strings.Trim(s, "0123456789") == ""
}

// Node is a connected worker node and the version it reported.
type Node struct {
	SiteID  string `json:"siteId"`
	Version string `json:"version,omitempty"`
}

// Status is what the dashboard shows about updates of the hub and its nodes.
type Status struct {
	Enabled            bool   `json:"enabled"`
	PillStatus         string `json:"pillStatus"`
	PillLabel          string `json:"pillLabel"`
	CurrentVersion     string `json:"currentVersion"`
	LatestVersion      string `json:"latestVersion,omitempty"`
	LatestTag          string `json:"latestTag,omitempty"`
	ReleaseURL         string `json:"releaseUrl,omitempty"`
	HubUpdateAvailable bool   `json:"hubUpdateAvailable"`
	OutdatedAgents     []Node `json:"outdatedAgents"`
	CheckedAt          int64  `json:"checkedAt,omitempty"`
	SigningKeySPKIB64  string `json:"signingKeySpkiB64"`
}

// Latest is the outcome of one look-up. A failed one has no Tag.
type Latest struct {
	Tag       string `json:"tag,omitempty"`
	URL       string `json:"url,omitempty"`
	CheckedAt int64  `json:"checkedAt"`
}

func (l Latest) validUntil() int64 {
	if l.Tag == "" {
		return l.CheckedAt + retryAfter.Milliseconds()
	}
	return l.CheckedAt + keepFor.Milliseconds()
}

// CheckInput is what a hub knows when the dashboard asks for the update status.
type CheckInput struct {
	CurrentVersion string `json:"currentVersion"`
	Nodes          []Node `json:"agents"`
	// Disable and DoNotTrack are the values of EDGEFETCH_DISABLE_UPDATE_CHECK and DO_NOT_TRACK.
	Disable    string `json:"disable"`
	DoNotTrack string `json:"doNotTrack"`
	// Latest is the look-up the hub kept from before, if any.
	Latest *Latest `json:"latest"`
	// Reply is the body GitHub just sent, or "" when the request failed. It is nil when nothing was asked.
	Reply *string `json:"reply"`
	Now   int64   `json:"now"`
}

// CheckResult is the status to show, or a request to make first.
type CheckResult struct {
	// FetchURL is set when the hub must ask GitHub and call Check again with the reply.
	FetchURL  string  `json:"fetchUrl,omitempty"`
	UserAgent string  `json:"userAgent,omitempty"`
	Status    Status  `json:"status"`
	Latest    *Latest `json:"latest,omitempty"`
	// ValidUntil is when the same question may have a new answer, in Unix milliseconds.
	ValidUntil int64 `json:"validUntil"`
}

// Check decides whether the hub or a node is out of date.
func Check(in CheckInput) CheckResult {
	current := strings.TrimPrefix(strings.TrimSpace(in.CurrentVersion), "v")
	label := current
	if _, version, err := NormalizeTag(current); err == nil {
		label = "v" + version
	}
	status := Status{PillLabel: label, CurrentVersion: label, OutdatedAgents: []Node{}, SigningKeySPKIB64: SigningKeySPKI}
	if disabled(in.Disable, in.DoNotTrack) {
		status.PillStatus = "disabled"
		return CheckResult{Status: status, ValidUntil: in.Now + keepFor.Milliseconds()}
	}
	status.Enabled = true

	latest := in.Latest
	if in.Reply != nil {
		latest = readLatest(*in.Reply, in.Now)
	} else if latest == nil || latest.validUntil() <= in.Now {
		return CheckResult{FetchURL: LatestURL, UserAgent: "EdgeFetch-Hub/" + current}
	}
	status.CheckedAt = latest.CheckedAt
	result := CheckResult{Latest: latest, ValidUntil: latest.validUntil()}
	if latest.Tag == "" {
		status.PillStatus = "unknown"
		result.Status = status
		return result
	}

	status.LatestTag, status.LatestVersion, status.ReleaseURL = latest.Tag, latest.Tag, latest.URL
	status.HubUpdateAvailable = Newer(latest.Tag, current)
	for _, node := range in.Nodes {
		if strings.TrimSpace(node.Version) == "" { // nodes from before versions were reported
			status.OutdatedAgents = append(status.OutdatedAgents, Node{SiteID: node.SiteID, Version: "legacy"})
		} else if tag, _, err := NormalizeTag(node.Version); err == nil && Newer(latest.Tag, tag) {
			status.OutdatedAgents = append(status.OutdatedAgents, Node{SiteID: node.SiteID, Version: tag})
		}
	}
	status.PillStatus, status.PillLabel = "up_to_date", "Up to date ("+label+")"
	if status.HubUpdateAvailable || len(status.OutdatedAgents) > 0 {
		status.PillStatus, status.PillLabel = "update_available", "Update available ("+latest.Tag+")"
	}
	result.Status = status
	return result
}

func disabled(setting, doNotTrack string) bool {
	return errorreport.DoNotTrack(doNotTrack) ||
		slices.Contains([]string{"1", "true", "yes", "on"}, strings.ToLower(strings.TrimSpace(setting)))
}

// readLatest reads GitHub's reply. Anything but a published release with a readable tag is a failed look-up.
func readLatest(reply string, now int64) *Latest {
	var release struct {
		TagName string `json:"tag_name"`
		HTMLURL string `json:"html_url"`
		Draft   bool   `json:"draft"`
	}
	if json.Unmarshal([]byte(reply), &release) != nil || release.Draft {
		return &Latest{CheckedAt: now}
	}
	tag, _, err := NormalizeTag(release.TagName)
	if err != nil {
		return &Latest{CheckedAt: now}
	}
	return &Latest{Tag: tag, URL: releasePage(release.HTMLURL, tag), CheckedAt: now}
}

// releasePage is the link behind the update notice. It stays inside this project's releases whatever the reply says.
func releasePage(raw, tag string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.User != nil || strings.Contains(u.Path, `\`) || path.Clean(u.Path) != u.Path || !strings.HasPrefix(u.String(), releasePages) {
		return releasePages + "tag/" + tag
	}
	return u.String()
}
