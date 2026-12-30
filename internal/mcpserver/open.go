package mcpserver

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/callerinput"
	"github.com/bartrumb/edgefetch/v2/internal/hubevent"
	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
)

// Caller is who sent a request.
type Caller struct {
	UserID       string   `json:"userId"`
	Role         string   `json:"role"`
	ActiveUserID string   `json:"activeUserId,omitempty"`
	ActiveRole   string   `json:"activeRole,omitempty"`
	Principal    string   `json:"principal"`
	Scopes       []string `json:"scopes"`
	UserAgent    string   `json:"userAgent"`
}

func (c Caller) normalized() Caller {
	if c.ActiveUserID != "" && c.ActiveUserID == c.UserID && c.ActiveRole != "" {
		c.Role = c.ActiveRole
	} else if c.Role == "" {
		if c.UserID == "owner" {
			c.Role = "owner"
		} else {
			c.Role = "member"
		}
	}
	return c
}

func (c Caller) authType() string {
	if c.Principal == "owner_token" || c.Principal == "mcp_token" {
		return "bearer_token"
	}
	if strings.HasPrefix(c.Principal, "key:") {
		return "caller_key"
	}
	return "oauth"
}

// Policy holds the owner's rules on who may call which tool.
type Policy struct {
	Rules []mcpfed.AccessRule `json:"rules"`
	// Unavailable: the rules could not be read, so only the owner may call tools.
	Unavailable bool `json:"unavailable"`
}

// Hub is the hub that answers.
type Hub struct {
	Name    string   `json:"name"`
	Version string   `json:"version"`
	Origin  string   `json:"origin"`
	Tools   []string `json:"tools"`  // the ones that this hub can run
	Policy  *Policy  `json:"policy"` // nil: every caller may call every tool
}

func (h Hub) info(icons bool) object {
	info := object{"name": h.Name, "version": h.Version}
	if origin := strings.TrimRight(strings.TrimSpace(h.Origin), "/"); icons && origin != "" {
		info["icons"] = []object{{"src": origin + "/favicon.png", "mimeType": "image/png", "sizes": []string{"32x32"}}}
	}
	return info
}

// Request is a POST to the MCP endpoint from a caller who has signed in.
type Request struct {
	Headers Headers `json:"headers"`
	Caller  Caller  `json:"caller"`
	Hub     Hub     `json:"hub"`
}

// Event is an entry for the activity log.
type Event = hubevent.Event

// Plan is what to do for a request. With a Problem, that is the whole reply. Without steps the reply is empty (202).
type Plan struct {
	Status           int    `json:"status"`
	Problem          object `json:"problem,omitempty"`
	Challenge        string `json:"challenge,omitempty"` // for the WWW-Authenticate header
	Version          string `json:"version,omitempty"`   // for the MCP-Protocol-Version header
	Batch            bool   `json:"batch"`               // reply with a list
	Private          bool   `json:"private"`             // no shared cache may keep the reply
	AuthType         string `json:"authType"`
	CallerRole       string `json:"callerRole,omitempty"`
	BoundedPrincipal string `json:"boundedPrincipal,omitempty"`
	BoundedUserAgent string `json:"boundedUserAgent,omitempty"`
	Steps            []Step `json:"steps"`
}

// Step is one message that gets a reply: the one in Answer, or the one that the tool call ends with.
type Step struct {
	Method        string  `json:"method"` // for the activity log
	BoundedMethod string  `json:"boundedMethod,omitempty"`
	Call          *Call   `json:"call,omitempty"`
	Answer        *Answer `json:"answer,omitempty"`
	Trace         object  `json:"trace,omitempty"` // attributes for the span of a tool call
}

// Call is a tool to run. Finish turns its outcome into the answer.
type Call struct {
	Name string                     `json:"name"`
	Args map[string]json.RawMessage `json:"args"`
	// OpenedSites are addresses to read although robots.txt closes them. RefuseSites says whether the caller may.
	OpenedSites []any `json:"openedSites,omitempty"`
	// View names the fields of the tool's body that Finish needs; nil: all of it. See [Call.Body].
	View  []string `json:"view,omitempty"`
	State State    `json:"state"`
}

// State is what Finish needs to know about a call. Hubs only pass it on.
type State struct {
	ID              json.RawMessage `json:"id"`
	Name            string          `json:"name"`
	Action          string          `json:"action,omitempty"`
	Fields          object          `json:"fields,omitempty"` // of every result in this version
	Echo            object          `json:"echo,omitempty"`   // fields of the call that the reply repeats
	ArtifactID      string          `json:"artifactId,omitempty"`
	PagedArtifact   string          `json:"pagedArtifact,omitempty"`
	IncludeMarkdown bool            `json:"includeMarkdown,omitempty"`
	FallbackSearch  bool            `json:"fallbackSearch,omitempty"`
	Warning         string          `json:"warning,omitempty"`
	Unknown         string          `json:"unknown,omitempty"` // names of arguments that the tool does not have
	Principal       string          `json:"principal"`
	AuthType        string          `json:"authType"`
	LoggedArgs      string          `json:"loggedArgs"`
}

// Open reads a request and decides what each message in it gets.
func Open(r Request, body []byte) Plan {
	r.Caller = r.Caller.normalized()
	boundedPrincipal, boundedUA, _ := hubevent.BoundMcpActivity(r.Caller.Principal, r.Caller.UserAgent, "")
	o := opening{Request: r, plan: Plan{
		Status:           200,
		AuthType:         r.Caller.authType(),
		CallerRole:       r.Caller.Role,
		BoundedPrincipal: boundedPrincipal,
		BoundedUserAgent: boundedUA,
		Steps:            []Step{},
	}}
	o.plan.Private = callerinput.IsPrivate(nil, r.Caller.UserID)
	if !json.Valid(body) {
		return o.refuse(400, errorReply(nil, codeParse, "Parse error", nil))
	}
	var batch []json.RawMessage
	if json.Unmarshal(body, &batch) == nil && batch != nil {
		return o.batch(batch)
	}
	m := readMessage(body)
	o.plan.Private = o.plan.Private || o.privateCall(m)
	version := negotiate(r.Headers, m)
	if version.problem != nil {
		return o.refuse(400, version.problem)
	}
	o.plan.Version, o.modern = version.version, version.modern()
	if scope := o.missingScope(m); scope != "" {
		o.plan.Challenge = fmt.Sprintf(
			`Bearer error="insufficient_scope", scope="%s", resource_metadata="%s/.well-known/oauth-protected-resource", error_description="OAuth scope %s is required for %s"`,
			scope, strings.TrimRight(r.Hub.Origin, "/"), scope, textOf(m.params["name"]))
		return o.refuse(403, errorReply(m.id, codeScope, "Insufficient OAuth scope: "+scope+" is required.", nil))
	}
	o.add(m)
	return o.plan
}

type opening struct {
	Request
	plan   Plan
	modern bool
}

func (o *opening) refuse(status int, problem object) Plan {
	o.plan.Status, o.plan.Problem = status, problem
	return o.plan
}

// batch answers a list of messages, which only the versions before 2026-07-28 have. Each message succeeds or fails
// alone.
func (o *opening) batch(batch []json.RawMessage) Plan {
	header := valueOf(o.Headers.Version)
	if header != "" && !slices.Contains(legacyVersions, header) {
		if slices.Contains(supportedVersions, header) {
			return o.refuse(400, errorReply(nil, codeInvalidRequest, "JSON-RPC batches are not supported in "+header, nil))
		}
		return o.refuse(400, unsupported(nil, header))
	}
	if len(batch) == 0 || len(batch) > maxBatch {
		return o.refuse(400, errorReply(nil, codeInvalidRequest, "Invalid batch length", nil))
	}
	o.plan.Batch, o.plan.Version = true, defaultVersion
	if header != "" {
		o.plan.Version = header
	}
	for _, raw := range batch {
		m := readMessage(raw)
		o.plan.Private = o.plan.Private || o.privateCall(m)
		o.add(m)
	}
	return o.plan
}

func (o *opening) privateCall(m message) bool {
	var args object
	return json.Unmarshal(m.params["arguments"], &args) == nil && callerinput.IsPrivate(args, o.Caller.UserID)
}

// missingScope is the scope that the caller lacks for a tool call, or "". A tool that does not exist needs none: the
// answer says that it does not exist.
func (o *opening) missingScope(m message) string {
	if !m.valid || m.isNotification() || m.method != "tools/call" {
		return ""
	}
	t, known := tools[textOf(m.params["name"])]
	if !known {
		return ""
	}
	return t.missingScope(o.Caller.Scopes)
}

func (o *opening) add(m message) {
	step := Step{Method: m.method}
	switch {
	case !m.valid:
		step.Method = ""
		step.Answer = &Answer{Reply: errorReply(m.id, codeInvalidRequest, "Invalid JSON-RPC 2.0 request", nil)}
	case m.isNotification():
		return
	case m.method == "tools/call":
		step = o.toolCall(m)
	default:
		step.Answer = o.answer(m)
	}
	if o.plan.Batch && step.Answer != nil {
		step.Answer.Status = 0 // one message does not decide the status of the whole reply
	}
	_, _, step.BoundedMethod = hubevent.BoundMcpActivity("", "", step.Method)
	o.plan.Steps = append(o.plan.Steps, step)
}

// fields are the ones that every result has since 2026-07-28.
func (o *opening) fields() object {
	if !o.modern {
		return object{}
	}
	return object{"resultType": "complete", "_meta": object{metaServerInfo: o.Hub.info(true)}}
}

// answer replies to every method but tools/call.
func (o *opening) answer(m message) *Answer {
	result := o.fields()
	out := &Answer{}
	capabilities := object{"tools": object{"listChanged": false}}
	switch m.method {
	case "server/discover":
		result = object{
			"resultType": "complete", "supportedVersions": supportedVersions, "capabilities": capabilities,
			"_meta": object{metaServerInfo: o.Hub.info(true)}, "instructions": instructions,
			"ttlMs": discoverMaxAgeMs, "cacheScope": "private",
		}
	case "subscriptions/listen":
		// The list of tools never changes while a client is connected, so there is nothing to listen to: the stream
		// confirms an empty list and ends in order, which tells the client not to connect again.
		meta := object{metaSubscription: m.id}
		out.Leading = []object{{
			"jsonrpc": "2.0", "method": "notifications/subscriptions/acknowledged",
			"params": object{"_meta": meta, "notifications": object{}},
		}}
		result = object{"resultType": "complete", "_meta": meta}
	case "initialize":
		version := initializeVersion(textOf(m.params["protocolVersion"]))
		client := textOf(fieldsOf(m.params["clientInfo"])["name"])
		result = object{
			"protocolVersion": version, "capabilities": capabilities,
			"serverInfo": o.Hub.info(version >= iconsSince), "instructions": instructions,
		}
		shown := client
		if shown == "" {
			shown = o.Caller.UserAgent
		}
		out.Event = o.event("mcp_initialize",
			fmt.Sprintf("MCP initialize from %s (%s, proto %s)", o.Caller.Principal, shown, version),
			object{"clientName": client, "protocolVersion": version, "userAgent": o.Caller.UserAgent})
	case "ping", "logging/setLevel":
	case "resources/list":
		result["resources"] = []any{}
	case "resources/templates/list":
		result["resourceTemplates"] = []any{}
	case "prompts/list":
		result["prompts"] = []any{}
	case "tools/list":
		out.Event = o.event("mcp_tools_list", "MCP tools/list queried by "+o.Caller.Principal, object{"userAgent": o.Caller.UserAgent})
		if o.policyUnavailable() {
			out.Reply = errorReply(m.id, codeInternal, "The hub's access policy is unavailable; try again.", nil)
			return out
		}
		definitions := []any{}
		for _, t := range o.allowedTools() {
			definitions = append(definitions, t.definition)
		}
		result["tools"] = definitions
		if o.modern {
			result["ttlMs"], result["cacheScope"] = listMaxAgeMs, "private"
		}
	default:
		out.Reply = errorReply(m.id, codeNoMethod, "Method not found: "+m.method, nil)
		if o.modern {
			out.Status = 404
		}
		return out
	}
	out.Reply = resultReply(m.id, result)
	return out
}

func (o *opening) event(name, summary string, details object) *Event {
	details["principal"], details["authType"] = o.Caller.Principal, o.Caller.authType()
	return logged(Event{Level: hubevent.Info, Category: "mcp", Name: name, Summary: summary, Details: details})
}

// logged is an entry as the log keeps it, so that the Worker can store it without asking Go again.
func logged(event Event) *Event {
	event = event.Bounded()
	return &event
}

func (o *opening) policyUnavailable() bool {
	return o.Hub.Policy != nil && o.Hub.Policy.Unavailable && o.Caller.Role != "owner"
}

func (o *opening) runnable() []listed {
	out := make([]listed, 0, len(listedTools()))
	for _, t := range listedTools() {
		if slices.Contains(o.Hub.Tools, t.name) {
			out = append(out, t)
		}
	}
	return out
}

func (o *opening) allowedTools() []listed {
	return slices.DeleteFunc(o.runnable(), func(t listed) bool { return o.policyRefusal(t.name) != "" })
}

// policyRefusal is why the owner's rules refuse a tool to the caller, or "".
func (o *opening) policyRefusal(name string) string {
	switch {
	case o.Hub.Policy == nil:
		return ""
	case o.policyUnavailable():
		return "policy_unavailable"
	}
	caller := mcpfed.AccessCaller{UserID: o.Caller.UserID, Role: o.Caller.Role}
	decision := mcpfed.EvaluateAccess(o.Hub.Policy.Rules, caller, "tool:"+name)
	if decision.Allowed {
		return ""
	}
	return decision.Reason
}

// toolCall checks a tools/call. The step has an answer when no tool is to run.
func (o *opening) toolCall(m message) Step {
	name := textOf(m.params["name"])
	step := Step{Method: "tools/call"}
	if name == "" {
		step.Answer = &Answer{Reply: errorReply(m.id, codeInvalidParams, "Missing tool name", nil)}
		return step
	}
	step.Method += ":" + name
	step.Trace = object{
		"rpc.system": "jsonrpc", "rpc.method": "tools/call", "mcp.tool.name": name, "mcp.auth.type": o.Caller.authType(),
		"mcp.principal": o.Caller.Principal, "mcp.protocol_version": o.plan.Version,
	}
	runnable := o.runnable()
	at := slices.IndexFunc(runnable, func(t listed) bool { return t.name == name })
	if _, known := tools[name]; known {
		if reason := o.policyRefusal(name); reason != "" {
			step.Answer = o.refusedByPolicy(m.id, name, reason)
			return step
		}
	}
	args := fieldsOf(m.params["arguments"])
	if args == nil {
		args = map[string]json.RawMessage{}
	}
	call := &Call{Name: name, Args: args, View: viewOf(name), State: State{
		ID: m.id, Name: name, Fields: o.fields(), Principal: o.Caller.Principal, AuthType: o.Caller.authType(),
		LoggedArgs: loggedArgs(args),
	}}
	if at >= 0 {
		call.State.Warning, call.State.Unknown = runnable[at].unknownArguments(args)
	}
	outcome := o.check(call, at >= 0)
	if outcome == nil {
		step.Call = call
		return step
	}
	answer := Finish(call.State, *outcome, nil)
	step.Answer = &answer
	if _, known := tools[name]; !known {
		// Such a name usually comes from a list that the client kept since before a deploy, so it must ask again.
		names := make([]string, len(runnable))
		for i, t := range runnable {
			names[i] = t.name
		}
		answer.Reply = errorReply(m.id, codeInvalidParams,
			"Unknown tool: "+name+". This hub does not provide it (its tools may have changed in a deploy); re-initialize the MCP session and call tools/list again.",
			object{"error": "unknown_tool", "tool": name, "reinitialize": true, "tools": names})
	}
	return step
}

func (o *opening) refusedByPolicy(id json.RawMessage, name, reason string) *Answer {
	return &Answer{
		Status: 403,
		Reply: errorReply(id, codePolicy, "Tool "+name+" is not permitted by the hub access policy.",
			object{"error": "forbidden_by_policy", "status": 403, "tool": name, "reason": reason}),
		Event: logged(Event{
			Level: "warn", Category: "admin", Name: "access_denied_tool",
			Summary: "Tool " + name + " denied by access policy for " + o.Caller.UserID,
			Details: object{"userId": o.Caller.UserID, "tool": name, "reason": reason, "principal": o.Caller.Principal},
		}),
	}
}

// check prepares the arguments of a call, or returns the outcome of one that may not run.
func (o *opening) check(call *Call, runnable bool) *Outcome {
	refused := func(text string) *Outcome { return &Outcome{Failed: true, Text: &text} }
	t, known := tools[call.Name]
	if !known {
		return refused("Unknown tool: " + call.Name)
	}
	if scope := t.missingScope(o.Caller.Scopes); scope != "" {
		return refused("Insufficient OAuth scope: " + scope + " is required.")
	}
	var args object
	_ = json.Unmarshal(compact(call.Args), &args)
	if t.readsPages && (o.Headers.HasCookie || callerinput.HasCookies(args)) {
		return &Outcome{Failed: true, Structured: true, Body: callerinput.CookiesRefused(callerinput.IsPrivate(args, o.Caller.UserID))}
	}
	if !runnable {
		return &Outcome{Failed: true, Body: object{"error": call.Name + "_not_configured"}}
	}
	var refusal object
	switch call.Name {
	case "query_mcp":
		refusal = o.checkQuery(call, args)
	case "scrape":
		refusal = o.checkScrape(call, args)
	}
	if refusal != nil {
		return &Outcome{Failed: true, Body: refusal}
	}
	if t.sites != nil {
		normalized, bad := normalizeRobotsArgs(call.Args)
		if bad != nil {
			return &Outcome{Failed: true, Body: bad}
		}
		call.Args = normalized
		args = object{}
		_ = json.Unmarshal(compact(call.Args), &args)
	}
	call.OpenedSites = t.openedSites(args)
	if call.OpenedSites != nil && len(call.OpenedSites) == 0 {
		return &Outcome{Failed: true, Body: robotsRefusalBody()}
	}
	if t.args != nil {
		call.Args = t.args(call.Args, &call.State)
	}
	return nil
}

func (o *opening) checkQuery(call *Call, args object) object {
	action, named := args["action"].(string)
	if !named || strings.TrimSpace(action) == "" {
		action = "list_connected"
	} else {
		action = strings.TrimSpace(action)
	}
	call.Args = maps.Clone(call.Args)
	call.Args["action"] = rawOf(action)
	call.State.Action = action
	if action != "list_connected" && !slices.Contains(o.Caller.Scopes, scopeMCP) {
		return object{"ok": false, "error": "insufficient_scope", "message": `OAuth scope mcp:call is required for action="` + action + `"`}
	}
	if _, ok, code, message := mcpfed.ParseAllowedMCPTools(call.Args["allowedMcpTools"]); !ok {
		return object{"ok": false, "error": code, "message": message}
	}
	return nil
}

// checkScrape checks scrape url/urls shape and connected-server permissions.
func (o *opening) checkScrape(_ *Call, args object) object {
	hasURL := trimmed(args["url"]) != ""
	rawURLs, hasURLsKey := args["urls"]
	if hasURLsKey && rawURLs != nil {
		if hasURL {
			return object{"ok": false, "error": "invalid_input", "message": "pass either url or urls, not both"}
		}
		entries, ok := rawURLs.([]any)
		if !ok || len(entries) == 0 || len(entries) > 15 {
			return object{"ok": false, "error": "invalid_urls", "message": "urls must contain 1 to 15 non-empty https:// URL strings"}
		}
		for _, entry := range entries {
			if trimmed(entry) == "" {
				return object{"ok": false, "error": "invalid_urls", "message": "urls must contain 1 to 15 non-empty https:// URL strings"}
			}
		}
		if actions, ok := args["actions"].([]any); ok && len(actions) > 0 {
			return object{"ok": false, "error": "actions_not_supported_for_multi_url", "message": "use single-URL scrape or interact when running browser actions"}
		}
		if formats, ok := args["formats"].([]any); ok {
			for _, f := range formats {
				if spec, _ := f.(map[string]any); f == any("screenshot") || spec["type"] == "screenshot" {
					return object{"ok": false, "error": "screenshot_not_supported_for_multi_url", "message": "use single-URL scrape or interact when capturing screenshots"}
				}
			}
		}
	}
	if _, problem := mcpfed.CheckScrape(args, slices.Contains(o.Caller.Scopes, scopeMCP)); problem != nil {
		return object{"ok": false, "error": problem.Code, "message": problem.Message}
	}
	return nil
}

const robotsRefusal = "Disabling robots.txt via MCP is not permitted."

func robotsRefusalBody() object {
	return object{
		"ok":         false,
		"error":      "robots_required",
		"message":    robotsRefusal,
		"retryable":  false,
		"via":        "hub",
		"durationMs": 0,
	}
}

// RefuseSites answers a call that asks to read pages robots.txt closes, unless the owner's list has every site.
func (c Call) RefuseSites(allowlist []string) *Answer {
	for _, site := range c.OpenedSites {
		if address, ok := site.(string); !ok || !mcpfed.IsRobotsBypassHostAllowed(address, allowlist) {
			answer := Finish(c.State, Outcome{Failed: true, Body: robotsRefusalBody()}, nil)
			return &answer
		}
	}
	return nil
}

// loggedArgs are the arguments worth a line in the activity log, with addresses that hold no secrets.
func loggedArgs(args map[string]json.RawMessage) string {
	logged := object{}
	if address := textOf(args["url"]); address != "" {
		logged["url"] = loggedURL(address)
	}
	var urls []json.RawMessage
	if json.Unmarshal(args["urls"], &urls) == nil && urls != nil {
		first := make([]string, min(len(urls), 5))
		for i := range first {
			first[i] = loggedURL(textOf(urls[i]))
		}
		logged["urlCount"], logged["urls"] = len(urls), first
	}
	for _, name := range []string{"kind", "target", "site"} {
		if value := textOf(args[name]); value != "" {
			logged[name] = value
		}
	}
	return cut(string(compact(logged)), 512)
}

func loggedURL(address string) string {
	address = strings.TrimSpace(address)
	if u, err := url.Parse(address); err == nil && u.Host != "" {
		return u.Scheme + "://" + u.Host + u.EscapedPath()
	}
	if end := strings.IndexAny(address, "?#"); end >= 0 {
		address = address[:end]
	}
	return cut(address, 200)
}

// cut shortens a text to at most limit bytes without splitting a character.
func cut(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	for limit > 0 && !utf8.RuneStart(text[limit]) {
		limit--
	}
	return text[:limit]
}
