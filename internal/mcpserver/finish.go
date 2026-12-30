package mcpserver

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
)

// Outcome is how a tool call went.
type Outcome struct {
	Status int  `json:"status"` // as HTTP has it; 0 when there is none
	Failed bool `json:"failed"`
	// Thrown is the error of a tool that did not finish.
	Thrown     *string `json:"thrown"`
	DurationMs int64   `json:"durationMs"`
	Text       *string `json:"text"` // a reply that is not JSON
	Body       object  `json:"-"`    // a reply of this package itself
	Structured bool    `json:"-"`    // the Body is also the structured content
}

func (o Outcome) failed() bool {
	return o.Failed || o.Status != 0 && (o.Status < 200 || o.Status >= 300)
}

// Answer is the reply to a message, and what to write in the log and the trace about it.
type Answer struct {
	Status  int      `json:"status,omitempty"`  // when it is not 200
	Leading []object `json:"leading,omitempty"` // messages that a stream sends before the reply
	Reply   object   `json:"reply"`
	// Fill: the first text of the reply is the body as JSON, without the fields in Remove, with Rename applied, and with the ones in Set.
	Fill    bool              `json:"fill,omitempty"`
	Remove  []string          `json:"remove,omitempty"`
	Rename  map[string]string `json:"rename,omitempty"`
	Set     object            `json:"set,omitempty"`
	Private bool              `json:"private,omitempty"`
	Event   *Event            `json:"event,omitempty"`
	Trace   object            `json:"trace,omitempty"` // attributes for the span of the call
	Failed  bool              `json:"failed,omitempty"`
}

// viewedFields are the fields of a body that Finish looks at.
var viewedFields = []string{
	"ok", "status", "outcome", "error", "message", "problem", "blocked", "waf", "retryable", "visibility", "nextOffset", "nextCursor", "matches",
	"reason", "emptyReason",
	"screenshotArtifactId", "screenshotNote", "actionScreenshots", "actionScreenshotArtifacts",
	"coverage", "unverifiedLeads", "fallbackSearch", "fallbackRan", "leadsDropped", "leadsDroppedReasons",
	"strictPay", "payUnknownExcludedCount", "payUnverifiedCount", "truncated", "markdownArtifactId", "url", "finalUrl",
}

// viewOf names the fields of a tool's body that Finish needs, or is nil for all of it. Pages can be larger than a
// call into the engine takes, so a hub passes these fields only, of a list its length and of a text the start.
func viewOf(name string) []string {
	if slices.Contains([]string{"list_agents", "discover_mcps", "query_mcp"}, name) {
		return nil
	}
	return viewedFields
}

// Body is the part of a tool's body that Finish needs.
func (c Call) Body(body map[string]any) json.RawMessage {
	if c.View == nil {
		return rawOf(body)
	}
	view := object{}
	for _, field := range c.View {
		switch value := body[field].(type) {
		case nil:
		case string:
			view[field] = cut(value, 1024)
		default:
			raw := rawOf(value)
			var list []json.RawMessage
			if json.Unmarshal(raw, &list) == nil && list != nil {
				view[field] = len(list)
			} else if len(raw) <= 1024 && string(raw) != "null" {
				view[field] = raw
			}
		}
	}
	return rawOf(view)
}

// Finish turns the outcome of a call into the answer. body is what [Call.Body] returns.
func Finish(call State, outcome Outcome, body json.RawMessage) Answer {
	f := finishing{State: call, failed: outcome.failed()}
	switch {
	case outcome.Thrown != nil:
		f.failed = true
		if slices.Contains([]string{"list_agents", "fetch_url", "fetch_batch"}, call.Name) {
			f.replace(object{"ok": false, "error": "hub_unavailable", "retryable": true, "via": "hub", "message": *outcome.Thrown})
		} else {
			f.replace(object{"ok": false, "error": "tool_execution_error", "retryable": false, "via": "hub", "message": *outcome.Thrown})
		}
	case outcome.Text != nil:
		f.text = outcome.Text
	case outcome.Body != nil:
		f.replace(outcome.Body)
		if outcome.Structured {
			f.structured = outcome.Body
		}
	default:
		f.read(outcome.Status, body)
	}
	return f.answer(outcome.DurationMs)
}

type finishing struct {
	State
	failed     bool
	replaced   bool
	body       object  // what the answer is judged by
	text       *string // nil: the hub fills in the body
	structured any
	set        object
	remove     []string
	rename     map[string]string
}

// replace answers with another body than the tool's.
func (f *finishing) replace(body object) {
	text := indented(body)
	f.body, f.text, f.replaced = body, &text, true
}

// read decides how the body of a tool is shown.
func (f *finishing) read(status int, raw json.RawMessage) {
	f.body, f.set = object{}, object{}
	_ = json.Unmarshal(raw, &f.body)
	if okVal, hasOK := f.body["ok"].(bool); hasOK && !okVal {
		f.failed = true
	}
	switch f.Name {
	case "list_agents":
		f.replace(publicFleet(f.body))
	case "scrape":
		f.dropStoredScreenshots()
		if !f.failed && f.body["truncated"] == true {
			if id, _ := f.body["markdownArtifactId"].(string); id != "" && f.body["nextOffset"] != nil {
				f.set["nextCall"] = object{
					"tool":      "read_artifact",
					"arguments": object{"artifactId": id, "offset": f.body["nextOffset"]},
				}
			}
		}
	case "crawl":
		f.remove = append(f.remove, "pageLimit")
	case "jobs":
		if !f.failed && f.FallbackSearch {
			legacyNode := f.body["fallbackSearch"] == nil
			if legacyNode {
				f.set["fallbackSearch"] = true
			}
			if legacyNode && f.body["coverage"] == "none" && f.body["fallbackRan"] == nil {
				f.set["fallbackRan"] = true
			}
		}
		if !f.failed && f.body["strictPay"] == true {
			if f.body["payUnknownExcludedCount"] == nil {
				f.set["payUnknownExcludedCount"] = 0
			}
			if unv, ok := f.body["payUnverifiedCount"].(float64); ok && unv > 0 {
				f.set["payEnrichmentIncomplete"] = true
				f.set["complete"] = false
				if f.body["coverage"] == "full" {
					f.set["coverage"] = "partial"
				}
			}
		}
		if !f.failed && f.body["coverage"] == "none" {
			hasLeads := false
			if n, ok := f.body["unverifiedLeads"].(float64); ok && n > 0 {
				hasLeads = true
			}
			if !hasLeads {
				fallbackAlreadyRan := f.FallbackSearch || f.body["fallbackRan"] == true || f.body["fallbackSearch"] == true
				if fallbackAlreadyRan {
					if dropped, ok := f.body["leadsDropped"].(float64); ok && dropped > 0 {
						f.set["suggestion"] = fmt.Sprintf(`No ATS board postings could be read (coverage="none"), and fallback web search found no verified company leads (%d off-topic or redirect hit(s) dropped); pass boardUrl / urls / domains if you know the company's job board.`, int(dropped))
					} else {
						f.set["suggestion"] = `No ATS board postings or matching web-search career leads were found (coverage="none"); pass boardUrl / urls / domains if you know the company's job board.`
					}
				} else {
					f.set["suggestion"] = `No ATS board postings could be read (coverage="none"); retry with fallbackSearch:true for web-search career leads, or pass boardUrl / urls / domains if you know the company's job board.`
				}
			}
		}
	case "interact":
		f.dropStoredScreenshots()
		f.remove = append(f.remove, "actionResults", "records", "returned", "total")
		if !f.failed {
			if u, _ := f.body["url"].(string); strings.TrimSpace(u) == "" {
				if fu, _ := f.body["finalUrl"].(string); strings.TrimSpace(fu) != "" {
					f.set["url"] = fu
				}
			}
		}
	case "company", "salaries":
		if !f.IncludeMarkdown {
			f.remove = append(f.remove, "markdown")
		}
	case "catalog":
		reason := strings.TrimSpace(strOf(f.body["reason"]))
		errCode := strings.TrimSpace(strOf(f.body["error"]))
		emptyReason := strings.TrimSpace(strOf(f.body["emptyReason"]))
		if emptyReason == "unsupported_storefront" || reason == "unsupported_storefront" {
			f.failed = false
			f.set["ok"] = true
			f.set["retryable"] = false
		} else if f.failed {
			code := reason
			if code == "" {
				code = errCode
			}
			if f.body["error"] == nil && reason != "" {
				f.set["error"] = reason
			}
			if f.body["retryable"] == nil {
				transient := slices.Contains([]string{
					"no_agents", "no_agent_connected", "hub_unavailable", "time_budget_exceeded", "sleep_budget_exceeded",
					"rate_limited", "robots_unreachable", "storage_unavailable", "catalog_records_unavailable", "catalog_busy",
				}, code)
				if !transient && code == "" {
					transient = status == 429 || status == 503 || status == 504
				}
				f.set["retryable"] = transient
			}
		}
	case "read_artifact":
		if f.failed {
			f.artifactFailure(status)
		} else {
			// MCP CallToolResult reserves top-level "content"; some MCP client bridges collide on an inner JSON
			// "content" string and collapse the reply to {}. Project "content" -> "text" (matching search_artifact).
			f.rename = map[string]string{"content": "text"}
			f.remove = append(f.remove, "content", "markdown")
			f.set["ok"] = true
			if id := f.ArtifactID; id != "" {
				f.set["artifactId"] = id
			} else if f.PagedArtifact != "" {
				f.set["artifactId"] = f.PagedArtifact
			}
			if f.PagedArtifact != "" && f.body["nextOffset"] != nil {
				f.set["limitClamped"] = true
				f.set["hint"] = inlineCapHint
			}
		}
	case "search_artifact":
		if f.failed {
			f.artifactFailure(status)
		} else {
			if f.PagedArtifact != "" && f.body["nextOffset"] != nil {
				f.set["artifactId"] = f.PagedArtifact
				f.set["limitClamped"] = true
				f.set["hint"] = inlineCapHint
			}
			if nc, _ := f.body["nextCursor"].(string); nc != "" && len(f.Echo) > 0 {
				nextArgs := maps.Clone(f.Echo)
				nextArgs["cursor"] = nc
				f.set["nextCall"] = object{"tool": "search_artifact", "arguments": nextArgs}
			}
		}
	case "search_collection":
		if f.failed {
			f.replace(object{"ok": false, "error": f.body["error"], "retryable": false, "via": "hub"})
		} else {
			f.set = f.Echo
		}
	case "find_extractors":
		f.set = object{"ok": true, "count": f.body["matches"]}
	case "discover_mcps", "query_mcp":
		f.untrusted(raw)
	}
	if f.failed && f.text == nil {
		if f.body["error"] == nil && f.set["error"] == nil {
			code := "request_failed"
			if blocked, ok := f.body["blocked"].(map[string]any); ok {
				if reason, _ := blocked["reason"].(string); strings.TrimSpace(reason) != "" {
					code = reason
				}
			}
			if code == "request_failed" {
				if outcome, _ := f.body["outcome"].(string); strings.TrimSpace(outcome) != "" && outcome != "ok" {
					code = outcome
				} else if status >= 400 {
					code = fmt.Sprintf("http_%d", status)
				}
			}
			f.set["error"] = code
		}
		if f.body["retryable"] == nil && f.set["retryable"] == nil {
			originStatus := 0
			if n, ok := f.body["status"].(float64); ok {
				originStatus = int(n)
			}
			isChallenge := strOf(f.body["outcome"]) == "challenge" || f.body["waf"] != nil
			retryable := !isChallenge && (status == 429 || status == 502 || status == 503 || status == 504 ||
				originStatus == 502 || originStatus == 503 || originStatus == 504)
			if blocked, ok := f.body["blocked"].(map[string]any); ok {
				if r, ok := blocked["retryable"].(bool); ok {
					retryable = r
				}
			}
			f.set["retryable"] = retryable
		}
	}
}

const inlineCapHint = "Output capped at 40000 characters for MCP clients; call read_artifact with this artifactId and offset=nextOffset for the rest, or pass allowLarge:true."

func strOf(v any) string {
	s, _ := v.(string)
	return s
}

// dropStoredScreenshots leaves out screenshots that the hub stored: the client can read them by their artifact ID.
func (f *finishing) dropStoredScreenshots() {
	if id, _ := f.body["screenshotArtifactId"].(string); id != "" {
		f.remove = append(f.remove, "screenshotBase64", "screenshot")
		if note, _ := f.body["screenshotNote"].(string); note == "" {
			f.set["screenshotNote"] = `PNG screenshot stored as an R2 artifact; call read_artifact({ artifactId: screenshotArtifactId }) to inspect as a native MCP image block (format: "image" is also supported; pass format: "raw" for base64).`
		}
	}
	// Screenshots of single steps are left out only when each one was stored, in the same order.
	taken, isList := f.body["actionScreenshots"].(float64)
	if stored, _ := f.body["actionScreenshotArtifacts"].(float64); isList && taken > 0 && taken == stored {
		f.remove = append(f.remove, "actionScreenshots")
		f.set["actionScreenshotsNote"] = `Per-action screenshots stored as artifacts; call read_artifact({ artifactId: actionScreenshotArtifacts[i].artifactId }) to inspect as native MCP image blocks (format: "image" is also supported; pass format: "raw" for base64).`
	}
}

// artifactFailure hides whether an artifact is missing, expired or somebody else's.
func (f *finishing) artifactFailure(status int) {
	code, _ := f.body["error"].(string)
	message, _ := f.body["message"].(string)
	if code == "artifact_not_found" || code == "artifact_expired" || status == 404 || status == 410 {
		status, code, message = 404, "artifact_not_found", "Artifact was not found or has expired."
	}
	out := object{"ok": false, "status": status, "via": "hub", "error": code, "retryable": false}
	if message != "" {
		out["message"] = message
	}
	f.replace(out)
}

var reAddresses = sync.OnceValue(func() []*regexp.Regexp {
	return []*regexp.Regexp{
		regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}(?::\d+)?\b`),
		regexp.MustCompile(`\[[0-9a-fA-F:]+\](?::\d+)?`),
	}
})

// publicFleet is the list of nodes without their own network addresses, which would tell where an origin is.
func publicFleet(fleet object) object {
	agents, _ := fleet["agents"].([]any)
	for _, entry := range agents {
		node, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		for _, field := range []string{"publicIp", "remoteAddr", "ip"} {
			delete(node, field)
		}
		if problem, _ := node["lastError"].(string); problem != "" {
			for _, re := range reAddresses() {
				problem = re.ReplaceAllString(problem, "[redacted-ip]")
			}
			node["lastError"] = problem
		}
		capabilities, _ := node["capabilities"].([]any)
		if node["browserSandbox"] == "off" && slices.Contains(capabilities, any("browser-v1")) {
			if conf, _ := node["browserConfinement"].(string); strings.TrimSpace(conf) == "" {
				node["browserConfinement"] = "unverified+loopback-proxy"
			}
		}
	}
	pins := []any{}
	affinities, _ := fleet["affinities"].([]any)
	for _, entry := range affinities {
		if pin, ok := entry.(map[string]any); ok {
			pins = append(pins, object{"siteId": pin["siteId"], "expiresAt": pin["expiresAt"]})
		}
	}
	if agents == nil {
		agents = []any{}
	}
	out := object{
		"connected": fleet["connected"], "trackerListVersion": nil, "agents": agents,
		"affinities": pins, "activeCooldownCount": len(pins),
	}
	if lists, _ := fleet["trackerListVersion"].(string); lists != "" {
		out["trackerListVersion"] = lists
	}
	if via, _ := fleet["via"].(string); via != "" {
		out["via"] = via
	}
	if _, hasDur := fleet["durationMs"]; hasDur {
		out["durationMs"] = fleet["durationMs"]
	}
	return out
}

var reWord = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[A-Za-z0-9_-]{1,48}$`) })

// untrusted wraps text of other servers, so that a model does not take it for instructions. The federation code cleans
// what query_mcp returns and says so; anything else is cleaned here.
func (f *finishing) untrusted(raw json.RawMessage) {
	parsed, err := mcpfed.ParseOrderedJSON(raw, 64)
	payload, ok := parsed.(mcpfed.OrderedObject)
	if err != nil || !ok {
		f.failed = true
		f.replace(object{"ok": false, "error": "invalid_reply", "retryable": false, "via": "hub"})
		return
	}
	report := readCleaning(f.body)
	if _, done := f.body["sanitized"].(bool); !done || f.Name == "discover_mcps" {
		found := mcpfed.SanitizeConnectorStructuredValue(payload, mcpfed.StructuredSanitizeOptions{
			MaxDepth: 12, MaxEntriesPerContainer: 256, MaxNodeBudget: 2_048, MaxStringChars: 16 << 10,
		})
		if payload, ok = found.Value.(mcpfed.OrderedObject); !ok {
			payload = mcpfed.OrderedObject{{Key: "data", Value: found.Value}}
		}
		report.sanitized = report.sanitized && found.Sanitized
		report.fully = report.fully && found.FullySanitized
		report.detected = report.detected || found.Detected
		report.scrubbed = report.scrubbed || found.Scrubbed
		report.triggers = append(report.triggers, found.Triggers...)
	}
	payload = report.addTo(payload)
	attributes := mcpfed.OrderedObject{{Key: "tool", Value: f.Name}}
	if reWord().MatchString(f.Action) {
		attributes = append(attributes, mcpfed.OrderedEntry{Key: "action", Value: f.Action})
	}
	if server, _ := f.body["server"].(string); f.Name == "query_mcp" && reWord().MatchString(server) {
		attributes = append(attributes, mcpfed.OrderedEntry{Key: "server", Value: server})
	}
	text := mcpfed.FormatFenceSafeUntrustedMCPEnvelope("untrusted_mcp_output", attributes, indented(payload), 0)
	f.text, f.structured = &text, payload
	if f.Name == "query_mcp" {
		f.failed = f.failed || f.body["ok"] == false || f.body["isError"] == true
	}
}

// cleaning is what was found while cleaning text of other servers.
type cleaning struct {
	sanitized, fully, detected, scrubbed bool
	triggers                             []string
}

func readCleaning(body object) cleaning {
	injection, _ := body["promptInjection"].(map[string]any)
	c := cleaning{
		sanitized: body["sanitized"] != false, fully: body["sanitized"] != false && body["fullySanitized"] != false,
		detected: injection["detected"] == true, scrubbed: injection["scrubbed"] == true,
	}
	triggers, _ := injection["triggers"].([]any)
	for _, trigger := range triggers {
		if text, ok := trigger.(string); ok {
			c.triggers = append(c.triggers, text)
		}
	}
	return c
}

func (c cleaning) addTo(body mcpfed.OrderedObject) mcpfed.OrderedObject {
	triggers := []string{}
	for _, trigger := range c.triggers {
		if !slices.Contains(triggers, trigger) {
			triggers = append(triggers, trigger)
		}
	}
	out := slices.DeleteFunc(slices.Clone(body), func(e mcpfed.OrderedEntry) bool {
		return e.Key == "sanitized" || e.Key == "fullySanitized" || e.Key == "promptInjection"
	})
	return append(out,
		mcpfed.OrderedEntry{Key: "sanitized", Value: c.sanitized},
		mcpfed.OrderedEntry{Key: "fullySanitized", Value: c.sanitized && c.fully},
		mcpfed.OrderedEntry{Key: "promptInjection", Value: object{"detected": c.detected, "scrubbed": c.scrubbed, "triggers": triggers}})
}

func (f *finishing) answer(durationMs int64) Answer {
	text := ""
	if f.text != nil {
		text = *f.text
	}
	content := []object{{"type": "text", "text": text}}
	if f.Warning != "" {
		content = append(content, object{"type": "text", "text": f.Warning})
	}
	result := object{"content": content}
	for name, value := range f.Fields {
		result[name] = value
	}
	if f.structured != nil {
		result["structuredContent"] = f.structured
	}
	if f.failed && f.replaced {
		// Ensure every f.replace() failure envelope carries ok:false, via, retryable, and durationMs
		// without clobbering pass-through f.fill responses whose raw reply already carries floored durationMs.
		patched := maps.Clone(f.body)
		if patched == nil {
			patched = object{}
		}
		if patched["ok"] == nil {
			patched["ok"] = false
		}
		if patched["via"] == nil {
			patched["via"] = "hub"
		}
		if patched["retryable"] == nil {
			patched["retryable"] = false
		}
		if patched["durationMs"] == nil {
			patched["durationMs"] = durationMs
		}
		text := indented(patched)
		f.body, f.text = patched, &text
		content[0] = object{"type": "text", "text": text}
		if f.structured != nil {
			f.structured = patched
		}
	}
	if f.failed {
		result["isError"] = true
	}
	trace := object{"mcp.is_error": f.failed}
	details := object{
		"principal": f.Principal, "authType": f.AuthType, "toolName": f.Name, "args": f.LoggedArgs,
		"durationMs": durationMs, "isError": f.failed,
	}
	if f.Unknown != "" {
		trace["mcp.unknown_arguments"], details["unknownArguments"] = f.Unknown, f.Unknown
	}
	switch status := f.body["status"].(type) {
	case float64:
		trace["http.response.status_code"] = int(status)
	case int:
		trace["http.response.status_code"] = status
	}
	for _, field := range []string{"outcome", "error"} {
		if label, _ := f.body[field].(string); label != "" {
			trace["edgefetch.outcome"] = cut(label, 64)
			break
		}
	}
	return Answer{
		Reply: resultReply(f.ID, result), Fill: f.text == nil, Remove: f.remove, Rename: f.rename, Set: f.set,
		Private: f.body["visibility"] == "private" || f.set["visibility"] == "private",
		Trace:   trace, Failed: f.failed,
		Event: logged(Event{
			Level: "info", Category: "mcp", Name: "mcp_tool_call",
			Summary: fmt.Sprintf("MCP %s called by %s (%dms)", f.Name, f.Principal, durationMs), Details: details,
		}),
	}
}

// FillIn puts the body into a reply that waits for it.
func (a *Answer) FillIn(body map[string]any) {
	if !a.Fill {
		return
	}
	shown := object{}
	for name, value := range body {
		if strings.HasPrefix(name, "_") {
			continue
		}
		if _, renamed := a.Rename[name]; renamed {
			continue
		}
		if !slices.Contains(a.Remove, name) {
			shown[name] = value
		}
	}
	for name, target := range a.Rename {
		value, ok := body[name]
		if !ok {
			continue
		}
		if existing, has := body[target]; !has || existing == nil {
			shown[target] = value
		}
	}
	for name, value := range a.Set {
		shown[name] = value
	}
	res := a.Reply["result"].(object)
	content := res["content"].([]object)
	content[0]["text"] = indented(shown)
	if imgData, ok := body["_mcpImageData"].(string); ok && imgData != "" {
		if mime, ok := body["_mcpImageMimeType"].(string); ok && mime != "" {
			content = append(content, object{"type": "image", "data": imgData, "mimeType": mime})
			res["content"] = content
		}
	}
	a.Fill = false
}
