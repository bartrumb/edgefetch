// Package hubevent writes the entries of the hub's activity log, which the dashboard shows: what was fetched, which nodes
// came and went, and what the owner changed. It does no I/O; each hub stores the entries its own way.
package hubevent

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/politeness"
)

// How serious an entry is. The log keeps MaxInfo entries of the first kind and MaxWarnings of the others, so that a busy
// day of fetches does not push out the last warning.
const (
	Info  = "info"
	Warn  = "warn"
	Error = "error"

	MaxInfo     = 200
	MaxWarnings = 150
)

// maxPerReply is how many requests of one reply get an entry.
const maxPerReply = 10

// Event is one entry.
type Event struct {
	Level    string         `json:"level"`
	Category string         `json:"category"`
	Name     string         `json:"event"`
	Summary  string         `json:"summary"`
	Details  map[string]any `json:"details"`
}

// Reply is a node's answer to a fetch call.
type Reply struct {
	// Source is what asked for the fetch, such as "scrape", if it is known.
	Source     string  `json:"source"`
	Target     string  `json:"target"`
	Via        string  `json:"via"`
	HTTPStatus int     `json:"httpStatus"`
	Results    []Fetch `json:"results"`
}

// Fetch is what a node says about one request it made.
type Fetch struct {
	ID              string `json:"id"`
	URL             string `json:"url"`
	Kind            string `json:"kind"`
	Status          int    `json:"status"`
	Outcome         string `json:"outcome"`
	Problem         string `json:"problem"`
	Bytes           int    `json:"bytes"`
	DurationMs      int64  `json:"durationMs"`
	BlockedTrackers *int   `json:"blockedTrackers"`
	Timing          Timing `json:"timing"`
	Trace           []Step `json:"trace"`
}

// Timing is how long the parts of a request took.
type Timing struct {
	DNSMs      int64  `json:"dnsMs"`
	ConnectMs  int64  `json:"connectMs"`
	TLSMs      int64  `json:"tlsMs"`
	TTFBMs     int64  `json:"ttfbMs"`
	Reused     bool   `json:"reused"`
	Proto      string `json:"proto"`
	RemoteAddr string `json:"remoteAddr"`
}

// Step is a decision that a node reports with a result.
type Step struct {
	Step string `json:"step"`
	Host string `json:"host"`
}

// ForReply returns the entries for a reply: one per request, or one for the call when it has no results.
func ForReply(reply Reply) []Event {
	if len(reply.Results) == 0 {
		level := Info
		if reply.HTTPStatus >= 400 {
			level = Error
		}
		return []Event{{
			Level: level, Category: "crawl", Name: "fetch_call",
			Summary: fmt.Sprintf("%sHTTP %d via %s", reply.prefix(), reply.HTTPStatus, reply.Via),
			Details: map[string]any{"source": reply.Source, "target": reply.Target, "via": reply.Via, "httpStatus": reply.HTTPStatus},
		}}
	}
	var events []Event
	if hosts := BypassedHosts(reply.trace()); len(hosts) > 0 {
		events = append(events, Event{
			Level: Warn, Category: "crawl", Name: "robots_bypass_used",
			Summary: "Owner-allowlisted robots.txt bypass used for " + strings.Join(hosts, ", "),
			Details: map[string]any{"hosts": strings.Join(hosts, ","), "source": reply.Source, "via": reply.Via},
		})
	}
	for _, f := range reply.Results[:min(len(reply.Results), maxPerReply)] {
		events = append(events, f.event(reply))
	}
	return events
}

func (r Reply) prefix() string {
	if r.Source == "" {
		return ""
	}
	return "[" + r.Source + "] "
}

func (r Reply) trace() []Step {
	var steps []Step
	for _, f := range r.Results {
		steps = append(steps, f.Trace...)
	}
	return steps
}

// BypassedHosts are the sites whose robots.txt the owner chose to ignore, as far as the steps say so.
func BypassedHosts(trace []Step) []string {
	hosts := []string{}
	seen := map[string]bool{"": true}
	for _, step := range trace {
		host := strings.ToLower(strings.TrimSpace(step.Host))
		if step.Step == "robots_bypass" && !seen[host] {
			seen[host] = true
			hosts = append(hosts, host)
		}
	}
	return hosts
}

func (f Fetch) event(reply Reply) Event {
	if f.Outcome == "" {
		f.Outcome = "error"
	}
	address := politeness.SanitizeURL(f.URL)
	details := map[string]any{
		"source": reply.Source, "target": reply.Target, "via": reply.Via, "id": f.ID, "url": address, "kind": f.Kind,
		"status": f.Status, "outcome": f.Outcome, "bytes": f.Bytes, "durationMs": f.DurationMs, "dnsMs": f.Timing.DNSMs,
		"connectMs": f.Timing.ConnectMs, "tlsMs": f.Timing.TLSMs, "ttfbMs": f.Timing.TTFBMs, "reused": f.Timing.Reused,
		"proto": f.Timing.Proto, "remoteAddr": f.Timing.RemoteAddr,
	}
	if f.Problem != "" {
		details["problem"] = f.Problem
	}
	notes := ""
	if f.Timing.Reused {
		notes = ", H2-reused"
	}
	if f.BlockedTrackers != nil {
		blocked := max(0, *f.BlockedTrackers)
		details["blockedTrackers"] = blocked
		if blocked > 0 {
			notes += fmt.Sprintf(", blocked=%d", blocked)
		}
	}
	return Event{
		Level: f.level(), Category: "crawl", Name: "fetch_url", Details: details,
		Summary: fmt.Sprintf("%s%d %s via %s — %s (%dms, ttfb=%dms%s)",
			reply.prefix(), f.Status, f.Outcome, reply.Via, cut(address, 140), f.DurationMs, f.Timing.TTFBMs, notes),
	}
}

// level is a warning when the site said no, and an error when there is no answer from it or its server failed.
func (f Fetch) level() string {
	switch f.Outcome {
	case "challenge", "stop", "payment_required", "content_signal_disallowed":
		return Warn
	}
	switch {
	case f.Status == 429 || f.Status == 402:
		return Warn
	case f.Outcome == "error" || f.Status >= 500 || f.Status == 0:
		return Error
	}
	return Info
}

// cut shortens a text to n bytes without splitting a character.
func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// NodeConnected is the entry for a node that connected.
func NodeConnected(siteID, arch, version string) Event {
	build := arch
	if version != "" {
		build = "v" + version + ", " + arch
	}
	return Event{
		Level: Info, Category: "agent", Name: "agent_ws_connected",
		Summary: fmt.Sprintf("Remote node %q (%s) connected over WebSocket", siteID, build),
		Details: map[string]any{"siteId": siteID, "arch": arch, "version": version},
	}
}

// NodeLeft is the entry for a node whose connection ended.
func NodeLeft(siteID string, code int, reason string) Event {
	return Event{
		Level: Warn, Category: "agent", Name: "agent_ws_closed",
		Summary: fmt.Sprintf("Remote node %q WebSocket closed (code %d)", siteID, code),
		Details: map[string]any{"siteId": siteID, "code": code, "reason": reason},
	}
}

// RobotsBypassUpdated is the entry for a new list of sites whose robots.txt is ignored.
func RobotsBypassUpdated(actor string, adminHosts []string, effective int) Event {
	return Event{
		Level: Warn, Category: "admin", Name: "robots_bypass_updated",
		Summary: fmt.Sprintf("Updated dynamic robots_bypass_hosts (%d admin hosts, %d effective)", len(adminHosts), effective),
		Details: map[string]any{"actor": actor, "adminCount": len(adminHosts), "effectiveCount": effective, "hosts": strings.Join(adminHosts, ",")},
	}
}

// RobotsBypassRejected is the entry for such a list that was refused.
func RobotsBypassRejected(actor, reason string) Event {
	return Event{
		Level: Warn, Category: "admin", Name: "robots_bypass_rejected",
		Summary: "Rejected invalid robots_bypass_hosts update (" + reason + ")",
		Details: map[string]any{"actor": actor, "error": reason},
	}
}
