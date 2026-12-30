// Package errorreport turns failed spans into reports for the opt-in error collector. A report says which part of
// EdgeFetch failed and how. It never names a site, a page, a user or an MCP server: every field is a number or one of a
// fixed set of words. telemetry/src/index.ts refuses anything else.
package errorreport

import (
	"cmp"
	"encoding/json"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/publichost"
)

// DefaultURL is the collector of the EdgeFetch project.
const DefaultURL = "https://telemetry.edgefetch.dev/v1/dev-errors"

// maxPerRequest is how many reports the collector takes at once.
const maxPerRequest = 8

// Report is everything that is sent about a failure.
type Report struct {
	SchemaVersion int    `json:"schemaVersion"`
	Version       string `json:"version"`
	Runtime       string `json:"runtime"`
	OS            string `json:"os"`
	Arch          string `json:"arch"`
	Mode          string `json:"mode"`
	SpanName      string `json:"spanName"`
	AdapterID     string `json:"adapterId"`
	WAFVendor     string `json:"wafVendor"`
	HTTPStatus    int    `json:"httpStatus"`
	ErrorClass    string `json:"errorClass"`
}

// Span is a finished span, with whatever addresses and messages it carries.
type Span struct {
	Name         string         `json:"name"`
	StatusOK     bool           `json:"statusOk"`
	ErrorMessage string         `json:"errorMessage"`
	Attributes   map[string]any `json:"attributes"`
}

// Sender describes the program that reports. Values it may not send become "unknown".
type Sender struct {
	Version string `json:"version"`
	Runtime string `json:"runtime"` // "go" or "workers"
	OS      string `json:"os"`
	Arch    string `json:"arch"`
	Mode    string `json:"mode"`
}

// DoNotTrack reports whether DO_NOT_TRACK asks for no reports: any value but an explicit no does
// (https://consoledonottrack.com).
func DoNotTrack(value string) bool {
	return !slices.Contains([]string{"", "0", "false", "no", "off", "unset"}, strings.ToLower(strings.TrimSpace(value)))
}

// State describes the effective opt-in error-reporting state for the dashboard and Worker.
type State struct {
	Enabled    bool   `json:"enabled"`
	Source     string `json:"source"`
	DoNotTrack bool   `json:"doNotTrack"`
	Endpoint   string `json:"endpoint"`
}

func isTelemetryYes(value string) bool {
	return slices.Contains([]string{"1", "true", "yes", "on"}, strings.ToLower(strings.TrimSpace(value)))
}

func isTelemetryExplicitOff(value string) bool {
	return slices.Contains([]string{"0", "false", "no", "off"}, strings.ToLower(strings.TrimSpace(value)))
}

// ResolveState computes the effective opt-in error telemetry state from DO_NOT_TRACK, admin setting, and env vars.
func ResolveState(doNotTrack, setting, envEnabled, configuredURL, configuredEndpoint string) State {
	rawEndpoint := cmp.Or(strings.TrimSpace(configuredURL), strings.TrimSpace(configuredEndpoint))
	endpoint := DefaultURL
	if rawEndpoint != "" {
		// An explicitly configured invalid collector URL fails closed; never redirect reports to DefaultURL.
		endpoint = Endpoint(rawEndpoint)
	}
	makeState := func(source string) State {
		return State{
			Enabled:    endpoint != "" && (source == "admin_opt_in" || source == "env"),
			Source:     source,
			DoNotTrack: source == "do_not_track",
			Endpoint:   endpoint,
		}
	}
	if DoNotTrack(doNotTrack) {
		return makeState("do_not_track")
	}
	if isTelemetryYes(setting) {
		return makeState("admin_opt_in")
	}
	if isTelemetryExplicitOff(setting) {
		return makeState("admin_opt_out")
	}
	if isTelemetryYes(envEnabled) {
		return makeState("env")
	}
	return makeState("default_off")
}

// Endpoint returns the collector to send to: the configured one, or the project's when none is configured. It returns
// "" for an address that cannot be a collector.
func Endpoint(configured string) string {
	configured = strings.TrimSpace(configured)
	if configured == "" {
		return DefaultURL
	}
	u, err := url.Parse(configured)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return ""
	}
	if ip, err := netip.ParseAddr(u.Hostname()); err == nil {
		if ip.Zone() != "" {
			return ""
		}
		ip = ip.Unmap()
		if !ip.IsLoopback() && !publichost.PublicAddr(ip) {
			return ""
		}
	} else if public, isAddr := publichost.Address(u.Hostname()); isAddr {
		if !public {
			return ""
		}
	} else if !publichost.Name(u.Hostname()) {
		return ""
	}
	u.RawQuery = ""
	if u.Path = strings.TrimRight(u.Path, "/"); u.Path == "" {
		u.Path = "/v1/dev-errors"
	}
	return u.String()
}

// MayReport reports whether any span in spans would be sent when opt-in error reporting is on.
func MayReport(spans []Span) bool {
	for _, span := range spans {
		if _, _, _, ok := classifySpan(span); ok {
			return true
		}
	}
	return false
}

// Body returns the request body that reports the failures among spans, or nil when there is nothing to report.
func Body(spans []Span, from Sender) []byte {
	var reports []Report
	for _, span := range spans {
		report, ok := reportOf(span, from)
		if !ok || slices.Contains(reports, report) {
			continue
		}
		if reports = append(reports, report); len(reports) == maxPerRequest {
			break
		}
	}
	var body any = map[string]any{"events": reports}
	switch len(reports) {
	case 0:
		return nil
	case 1:
		body = reports[0]
	}
	raw, _ := json.Marshal(body) // plain strings and numbers only
	return raw
}

// The patterns take 130 KB, so they wait for the first report.
var (
	versionPattern = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`^(?:\d{1,3}\.\d{1,3}\.\d{1,4}(?:-(?:alpha|beta|rc)(?:\.\d{1,3})?)?|dev)$`)
	})
	spanNamePattern = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`^(?:edgefetch\.(?:go|http|scrape|batch_scrape|ingest_tab|fetch|extract|search|` +
			`collection_search|jobs|catalog|map|crawl|interact|agent|agents|browser|bug_report|mcp|mcp_registry|mcp_query|llm|` +
			`dispatch|admin|oauth|artifacts|hub|spa_fallback|span|cache|overflow|ingest|webhook|capabilities|extractors|hosts)` +
			`(?:\.[a-z0-9_]{1,24}){0,2}|cache:(?:r2-d1|private-r2|304))$`)
	})
)

var (
	runtimes         = []string{"workers", "node", "deno", "go"}
	operatingSystems = []string{"linux", "darwin", "windows", "freebsd", "openbsd", "netbsd", "android", "aix", "cloudflare"}
	architectures    = []string{"amd64", "arm64", "arm", "386", "riscv64", "ppc64", "ppc64le", "s390x", "v8"}
	modes            = []string{"hub", "agent", "server", "serve", "mcp", "desktop", "cli"}
	wafVendors       = []string{
		"cloudflare", "akamai", "datadome", "perimeterx", "aws-waf", "imperva", "vercel", "fastly", "kasada", "sucuri", "f5",
		"radware", "turnstile", "hcaptcha", "recaptcha", "generic",
	}
)

// otherAdapters are the adapter ids that spans carry and no manifest has: job boards, site builders and file formats.
var otherAdapters = []string{
	"arbeitnow", "ashby", "ashby-board", "ashby-job", "atom", "bamboohr", "bigcommerce", "blogger", "bluesky",
	"breezyhr", "bubble", "craft-cms", "datacite", "defuddle", "discourse", "dockerhub", "docsify", "docusaurus",
	"drupal", "duda", "federalregister", "framer", "gatsby-page-data", "gem", "gem-board", "generic", "ghost", "github",
	"gitlab", "godaddy-builder", "greenhouse", "greenhouse-job", "greenhouse-lever", "himalayas", "homebrew", "ipynb",
	"jimdo", "jobicy", "joomla", "jsonld", "jsr", "kajabi", "lemmy", "lever", "lever-job", "llms-txt", "mastodon",
	"mcp-federated", "mkdocs-material", "news-feeds", "nextra", "notion", "npm", "nuget", "openapi", "opencart",
	"oracle-hcm", "pdf", "pdf-ocr", "podia", "pypi", "reddit", "remoteok", "rss", "salesforce-experience-cloud",
	"sap-rmk", "schema-org", "sitemap", "squarespace", "ssr-hydration", "stackexchange", "storybook", "substack",
	"swagger-ui", "teachable", "themuse", "thinkific", "typo3", "unknown", "vitepress", "wayback", "webflow",
	"weworkremotely", "wix", "wordpress", "wordpress-rest", "workday", "workday-board", "workday-cxs", "workday-job",
	"workingnomads", "youtube",
}

// An adapter id that is not EdgeFetch's own could name a customer's site, so only these are sent.
var knownAdapters = sync.OnceValue(func() map[string]bool {
	known := map[string]bool{}
	for _, id := range slices.Concat(otherAdapters, extract.AdapterIDs()) {
		known[id] = true
	}
	return known
})

func adapterOf(attribute string) string {
	id, _, _ := strings.Cut(attribute, ",")
	id = strings.ToLower(strings.TrimSpace(id))
	if id == "" {
		return ""
	}
	if strings.HasPrefix(id, "mcp:") { // mcp:<server>:<tool>
		return "mcp-federated"
	}
	if slices.Contains(otherAdapters, id) {
		return id
	}
	if !knownAdapters()[id] {
		return ""
	}
	return id
}

func oneOf(words []string, value, otherwise string) string {
	if value = strings.ToLower(strings.TrimSpace(value)); slices.Contains(words, value) {
		return value
	}
	return otherwise
}

func versionOf(raw string) string {
	// What follows a + describes the build, and may name the machine.
	version, _, _ := strings.Cut(strings.TrimPrefix(strings.TrimSpace(raw), "v"), "+")
	if !versionPattern().MatchString(version) {
		return "unknown"
	}
	return version
}

func spanAttrText(attrs map[string]any, names ...string) string {
	for _, name := range names {
		if s, _ := attrs[name].(string); strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

// classifySpan decides whether a span should be reported without compiling report regexes or loading adapter manifests.
func classifySpan(span Span) (vendor, outcome string, status int, ok bool) {
	vendor = oneOf(wafVendors, spanAttrText(span.Attributes, "edgefetch.waf.vendor", "waf.vendor"), "")
	outcome = strings.ToLower(spanAttrText(span.Attributes, "crawler.outcome", "edgefetch.outcome"))
	status = statusOf(span.Attributes)

	failed := !span.StatusOK || vendor != "" || slices.Contains([]string{"challenge", "rate_limited", "error"}, outcome)
	isExpected := slices.Contains([]string{"not_found", "gone", "skip", "blocked"}, outcome) || status == 404 || status == 410
	// A tool call that failed says nothing about why.
	isBareToolError := span.Name == "edgefetch.mcp.tool" && span.ErrorMessage == "mcp_tool_error" && status < 500 &&
		outcome != "error" && outcome != "rate_limited"
	if !failed || (vendor == "" && (isExpected || isBareToolError)) {
		return "", "", 0, false
	}
	return vendor, outcome, status, true
}

// reportOf returns false for a span that did not fail, and for one that failed as it should: a missing page, a page that
// robots.txt or the address rules keep EdgeFetch from.
func reportOf(span Span, from Sender) (Report, bool) {
	vendor, outcome, status, ok := classifySpan(span)
	if !ok {
		return Report{}, false
	}

	name := strings.TrimSpace(span.Name)
	if !spanNamePattern().MatchString(name) {
		name = "edgefetch.span"
	}
	return Report{
		SchemaVersion: 1,
		Version:       versionOf(from.Version),
		Runtime:       oneOf(runtimes, from.Runtime, "go"),
		OS:            oneOf(operatingSystems, from.OS, "unknown"),
		Arch:          oneOf(architectures, from.Arch, "unknown"),
		Mode:          oneOf(modes, from.Mode, "server"),
		SpanName:      name,
		AdapterID:     adapterOf(spanAttrText(span.Attributes, "edgefetch.adapter_id", "adapter.id")),
		WAFVendor:     vendor,
		HTTPStatus:    status,
		ErrorClass:    errorClass(status, outcome, vendor, strings.ToLower(span.ErrorMessage)),
	}, true
}

func statusOf(attributes map[string]any) int {
	status := 0
	for _, name := range []string{"http.response.status_code", "http.status_code"} {
		switch v := attributes[name].(type) {
		case int:
			status = v
		case int64:
			status = int(v)
		case float64:
			status = int(v)
		case string:
			status, _ = strconv.Atoi(strings.TrimSpace(v))
		default:
			continue
		}
		break
	}
	if status < 0 || status > 599 {
		return 0
	}
	return status
}

var classOfOutcome = map[string]string{
	"challenge": "waf_challenge", "rate_limited": "rate_limited", "payment_required": "payment_required",
	"blocked_ssrf": "ssrf_blocked", "dns_not_found": "dns_error",
}

// classOfMessage is read in order.
var classOfMessage = []struct {
	class string
	words []string
}{
	{"robots_disallowed", []string{"robots"}},
	{"ssrf_blocked", []string{"non-public", "ssrf", "refusing dial", "private"}},
	{"timeout", []string{"deadline exceeded", "timeout", "timed out", "aborted"}},
	{"tls_error", []string{"tls", "x509", "certificate"}},
	{"dns_error", []string{"no such host", "dns", "enotfound"}},
	{"connect_error", []string{"connection refused", "connection reset", "econnrefused", "econnreset", "connect", "dial"}},
	{"browser_error", []string{"browser", "chromium", "cdp"}},
	{"adapter_error", []string{"adapter", "extractor"}},
}

var classOfStatus = map[int]string{401: "http_401", 402: "payment_required", 403: "http_403", 404: "http_404", 429: "rate_limited"}

func errorClass(status int, outcome, vendor, message string) string {
	if class := classOfOutcome[outcome]; class != "" {
		return class
	}
	if outcome == "blocked" && !strings.Contains(message, "robots") {
		return "waf_block"
	}
	if vendor != "" && outcome != "blocked" {
		if status == 429 {
			return "rate_limited"
		}
		return "waf_challenge"
	}
	for _, c := range classOfMessage {
		if slices.ContainsFunc(c.words, func(word string) bool { return strings.Contains(message, word) }) {
			return c.class
		}
	}
	switch {
	case classOfStatus[status] != "":
		return classOfStatus[status]
	case status >= 500:
		return "http_5xx"
	case status >= 400:
		return "http_4xx"
	default:
		return "internal_error"
	}
}
