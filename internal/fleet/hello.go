package fleet

import (
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/bartrumb/edgefetch/v2/internal/publichost"
)

// MinRelayVersion is the first node version whose built-in hub follows every option of a request that is handed to it.
const MinRelayVersion = "2.9.4"

// Hello is what a node says about itself, in the headers of its connection and in its agent_hello message. A hub
// believes none of it before Clean.
type Hello struct {
	Arch               string   `json:"arch,omitempty"`
	Version            string   `json:"version,omitempty"`
	GoVersion          string   `json:"goVersion,omitempty"`
	BrowserVersion     string   `json:"browserVersion,omitempty"`
	BrowserSandbox     Sandbox  `json:"browserSandbox,omitempty"`
	TrackerListVersion string   `json:"trackerListVersion,omitempty"`
	PublicIP           string   `json:"publicIp,omitempty"`
	Capabilities       []string `json:"capabilities,omitempty"`
	MaxJobs            Count    `json:"maxJobs,omitempty"`
	// Relay is set by Clean for a version that can answer whole requests.
	Relay bool `json:"relay,omitempty"`
}

// Sandbox is "on", "off" or "unknown". Nodes also send true, false and other words for them.
type Sandbox string

// UnmarshalJSON accepts a word or a boolean. Numbers and other JSON types are ignored.
func (s *Sandbox) UnmarshalJSON(data []byte) error {
	var word string
	if json.Unmarshal(data, &word) == nil {
		*s = Sandbox(word)
		return nil
	}
	var flag bool
	if json.Unmarshal(data, &flag) == nil {
		if flag {
			*s = "true"
		} else {
			*s = "false"
		}
		return nil
	}
	*s = ""
	return nil
}

// Count is a whole number, which headers carry as text.
type Count int

// UnmarshalJSON reads a number or its text. Anything else counts as not said.
func (c *Count) UnmarshalJSON(data []byte) error {
	*c = ReadCount(strings.Trim(string(data), `"`))
	return nil
}

// ReadCount reads a positive whole number, or 0.
func ReadCount(raw string) Count {
	s := strings.TrimSpace(raw)
	if s == "" || s[0] < '0' || s[0] > '9' {
		return 0
	}
	n, _ := strconv.Atoi(s) // 0 when it is not a number, the largest int when it is too large
	return Count(max(n, 0))
}

var helloFormats = sync.OnceValue(func() (f struct{ arch, version, goVersion, browser, capability *regexp.Regexp }) {
	f.arch = regexp.MustCompile(`^[a-z0-9_-]{1,24}$`)
	f.version = regexp.MustCompile(`^[0-9A-Za-z._+-]{1,32}$`)
	f.goVersion = regexp.MustCompile(`^(?i:go|mv3-)[0-9A-Za-z._+-]{1,28}$`)
	f.browser = regexp.MustCompile(`^[A-Za-z0-9._/: ()+-]{1,96}$`)
	f.capability = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)
	return f
})

var sandboxWords = map[string]Sandbox{
	"on": "on", "true": "on", "1": "on", "enabled": "on",
	"off": "off", "false": "off", "0": "off", "disabled": "off",
	"unknown": "unknown",
}

// Clean returns h with everything in one form, and without what does not look like its kind.
func (h Hello) Clean() Hello {
	formats := helloFormats()
	matching := func(format *regexp.Regexp, raw string) string {
		if raw = strings.TrimSpace(raw); format.MatchString(raw) {
			return raw
		}
		return ""
	}
	out := Hello{
		Arch:               matching(formats.arch, strings.ToLower(h.Arch)),
		Version:            matching(formats.version, trimV(h.Version)),
		GoVersion:          matching(formats.goVersion, h.GoVersion),
		BrowserVersion:     matching(formats.browser, h.BrowserVersion),
		BrowserSandbox:     sandboxWords[strings.ToLower(strings.TrimSpace(string(h.BrowserSandbox)))],
		TrackerListVersion: matching(formats.version, trimV(h.TrackerListVersion)),
	}
	first, _, _ := strings.Cut(h.PublicIP, ",")
	if addr, ok := publichost.ClientAddr(first); ok {
		out.PublicIP = addr.String()
	}
	for _, raw := range h.Capabilities {
		if c := matching(formats.capability, strings.ToLower(raw)); c != "" && !slices.Contains(out.Capabilities, c) {
			out.Capabilities = append(out.Capabilities, c)
		}
	}
	if h.MaxJobs > 0 {
		out.MaxJobs = Count(ClampMaxJobs(int(h.MaxJobs)))
	}
	out.Relay = atLeast(out.Version, MinRelayVersion)
	return out
}

func trimV(version string) string {
	version = strings.TrimSpace(version)
	return strings.TrimPrefix(strings.TrimPrefix(version, "v"), "V")
}

// atLeast compares two versions of the form 1.2.3. A pre-release comes before its release.
func atLeast(version, wanted string) bool {
	core, pre, hasDash := strings.Cut(version, "-")
	if hasDash && pre == "" {
		return false
	}
	have, ok := numbers(core)
	if !ok {
		return false
	}
	want, _ := numbers(wanted)
	if c := slices.Compare(have, want); c != 0 {
		return c > 0
	}
	return pre == ""
}

func numbers(version string) ([]int, bool) {
	parts := strings.Split(version, ".")
	out := make([]int, len(parts))
	for i, part := range parts {
		if part == "" || part[0] < '0' || part[0] > '9' {
			return nil, false
		}
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return nil, false
		}
		out[i] = n
	}
	return out, len(out) == 3
}

// ParseHello reads a Hello as a hub got it and cleans it. Each field is read independently so one mistyped field does
// not drop valid fields in the same frame; capabilities may be a string array (non-strings ignored) or comma-separated.
func ParseHello(data []byte) (Hello, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return Hello{}, err
	}
	var h Hello
	readString := func(key string, dst *string) {
		if raw, ok := fields[key]; ok {
			var s string
			if json.Unmarshal(raw, &s) == nil {
				*dst = s
			}
		}
	}
	readString("arch", &h.Arch)
	readString("version", &h.Version)
	readString("goVersion", &h.GoVersion)
	readString("browserVersion", &h.BrowserVersion)
	readString("trackerListVersion", &h.TrackerListVersion)
	readString("publicIp", &h.PublicIP)
	if raw, ok := fields["browserSandbox"]; ok {
		var sb Sandbox
		if json.Unmarshal(raw, &sb) == nil {
			h.BrowserSandbox = sb
		}
	}
	if raw, ok := fields["maxJobs"]; ok {
		var c Count
		if json.Unmarshal(raw, &c) == nil {
			h.MaxJobs = c
		}
	}
	if raw, ok := fields["capabilities"]; ok {
		var list []any
		if json.Unmarshal(raw, &list) == nil {
			for _, item := range list {
				if s, ok := item.(string); ok {
					h.Capabilities = append(h.Capabilities, s)
				}
			}
		} else {
			var csv string
			if json.Unmarshal(raw, &csv) == nil {
				h.Capabilities = strings.Split(csv, ",")
			}
		}
	}
	return h.Clean(), nil
}
