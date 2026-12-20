package otlp

import (
	"bytes"
	"encoding/json"
	"math"
	"regexp"
	"strings"
	"sync"
	"time"
)

// MaxFetchSpans is how many requests of one node reply get a span.
const MaxFetchSpans = 32

// optFloat decodes an optional JSON number without turning wrong non-null JSON types into 0.
type optFloat struct {
	value float64
	valid bool
}

func (o *optFloat) UnmarshalJSON(raw []byte) error {
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil
	}
	var n float64
	if err := json.Unmarshal(raw, &n); err == nil && !math.IsNaN(n) && !math.IsInf(n, 0) {
		o.value, o.valid = n, true
	}
	return nil
}

// fetchReport is what a node says about one request it made. Wrong types are read as missing.
type fetchReport struct {
	URL             string   `json:"url"`
	Kind            string   `json:"kind"`
	Status          float64  `json:"status"`
	Outcome         string   `json:"outcome"`
	Problem         string   `json:"problem"`
	DurationMs      optFloat `json:"durationMs"`
	Rendered        bool     `json:"rendered"`
	BlockedTrackers optFloat `json:"blockedTrackers"`
	ExpectedMiss    bool     `json:"expectedMiss"`
	WAF             struct {
		Vendor string `json:"vendor"`
	} `json:"waf"`
	Trace []struct {
		Step string `json:"step"`
		Host string `json:"host"`
	} `json:"trace"`
	Timing struct {
		DNSMs     float64 `json:"dnsMs"`
		ConnectMs float64 `json:"connectMs"`
		TLSMs     float64 `json:"tlsMs"`
		TTFBMs    float64 `json:"ttfbMs"`
		Reused    bool    `json:"reused"`
		Proto     string  `json:"proto"`
	} `json:"timing"`
}

var reFetchKind = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[a-z0-9_-]{1,24}$`) })

// FetchSpans turns the requests of a node's reply into spans, so that a trace shows them even if the node exports none.
// They have no IDs yet.
func FetchSpans(reports []json.RawMessage, via string, end time.Time) []Span {
	end = clampTime(end)
	spans := make([]Span, 0, min(len(reports), MaxFetchSpans))
	for _, raw := range reports {
		if len(spans) >= MaxFetchSpans {
			break
		}
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 || trimmed[0] != '{' {
			continue
		}
		var r fetchReport
		_ = json.Unmarshal(trimmed, &r)
		spans = append(spans, r.span(via, end))
	}
	return spans
}

func (r fetchReport) span(via string, end time.Time) Span {
	outcome := r.Outcome
	if outcome == "" {
		outcome = "unknown"
	}
	if r.ExpectedMiss && outcome != "ok" {
		outcome = "not_found"
	}
	duration := r.Timing.TTFBMs
	if r.DurationMs.valid {
		duration = r.DurationMs.value
	}
	status := wholeNumber(r.Status, 999)
	kind := strings.ToLower(strings.TrimSpace(r.Kind))
	if !reFetchKind().MatchString(kind) {
		kind = "page"
	}
	ok := status == 404 && r.WAF.Vendor == ""
	switch outcome {
	case "ok", "gone", "not_found", "skip":
		ok = true
	}
	attributes := map[string]any{
		"url.full":                  r.URL,
		"http.response.status_code": status,
		"crawler.via":               via,
		"crawler.outcome":           outcome,
		"crawler.rendered":          r.Rendered,
		"net.dns_ms":                wholeNumber(r.Timing.DNSMs, maxMs),
		"net.connect_ms":            wholeNumber(r.Timing.ConnectMs, maxMs),
		"net.tls_ms":                wholeNumber(r.Timing.TLSMs, maxMs),
		"net.ttfb_ms":               wholeNumber(r.Timing.TTFBMs, maxMs),
		"net.conn_reused":           r.Timing.Reused,
	}
	for key, value := range map[string]string{
		"crawler.problem":              Problem(r.Problem),
		"edgefetch.waf.vendor":         r.WAF.Vendor,
		"network.protocol.name":        r.Timing.Proto,
		"edgefetch.robots.bypass_host": strings.Join(r.bypassedHosts(), ","),
	} {
		if value != "" {
			attributes[key] = value
		}
	}
	if attributes["edgefetch.robots.bypass_host"] != nil {
		attributes["edgefetch.robots.bypassed"] = true
	}
	if r.ExpectedMiss && r.Outcome != "ok" {
		attributes["edgefetch.expected_miss"] = true
	}
	if r.BlockedTrackers.valid {
		attributes["browser.blocked_trackers"] = wholeNumber(r.BlockedTrackers.value, maxMs)
	}
	start := clampTime(end.Add(-time.Duration(max(1, wholeNumber(duration, maxMs))) * time.Millisecond))
	return Redact(Span{Name: "edgefetch.fetch." + kind, Kind: 3, Start: start, End: end, StatusOK: ok, Attributes: attributes})
}

// bypassedHosts are the hosts whose robots.txt the owner chose to ignore.
func (r fetchReport) bypassedHosts() []string {
	var hosts []string
	seen := map[string]bool{"": true}
	for _, step := range r.Trace {
		host := strings.ToLower(strings.TrimSpace(step.Host))
		if step.Step == "robots_bypass" && !seen[host] {
			seen[host] = true
			hosts = append(hosts, host)
		}
	}
	return hosts
}

const maxMs = 86_400_000 // a day

func wholeNumber(n float64, limit int) int { return int(max(0, min(float64(limit), n))) }
