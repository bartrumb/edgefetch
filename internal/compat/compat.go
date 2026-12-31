// Package compat maps the requests of Firecrawl v2 and Tavily clients to this hub's own routes, and the answers back to
// what those clients read. A hub signs the caller in, opens the request with Open, runs the action and shapes the answer.
package compat

import (
	"encoding/json"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/callerinput"
	"github.com/bartrumb/edgefetch/v2/internal/websearch"
)

const (
	scopeRead          = "crawl:read"
	scopeFetch         = "crawl:fetch"
	MaxUnauthBodyBytes = 64 * 1024
)

type object = map[string]any

// Request is a call as it came in. Body is its text, empty for a method without one.
type Request struct {
	Method string `json:"method"`
	// Path is the path as sent, with its escapes.
	Path   string `json:"path"`
	Query  string `json:"query"`
	Accept string `json:"accept"`
	// Scopes of the caller: nil when nobody signed in, empty when a good key has none of the scopes.
	Scopes    []string `json:"scopes"`
	UserID    string   `json:"userId"`
	HasCookie bool     `json:"hasCookie"`
	// BodyProblem says why there is no body: "too_large" or "read_error".
	BodyProblem string `json:"bodyProblem"`
}

// Plan is what a call gets: a refusal, or an action with the request for it and the shapes of its answer.
type Plan struct {
	Refusal *Refusal `json:"refusal,omitempty"`
	// Key came in the body of a call that nobody else may make. If it is not a key of the hub, the answer is WrongKey.
	Key      string   `json:"key,omitempty"`
	WrongKey *Refusal `json:"wrongKey,omitempty"`

	Action  string `json:"action"`
	Source  string `json:"source,omitempty"`
	ID      string `json:"id,omitempty"`
	Payload object `json:"payload,omitempty"`
	Private bool   `json:"private"`
	// Address is the path under which the client asks for a started job; its ID follows.
	Address string `json:"address,omitempty"`
	Offset  int    `json:"offset"`
	Limit   int    `json:"limit"`
	Good    Shape  `json:"good"`
	Failed  Shape  `json:"failed"`
}

type Refusal struct {
	Status  int    `json:"status"`
	Body    object `json:"body"`
	Private bool   `json:"private"`
	Scope   string `json:"scope,omitempty"`
}

// Shape says how an answer of the hub reads for the client. The pages in an answer can be too large to pass through the
// engine, so the hub applies the shape itself.
type Shape struct {
	// Set holds fields that do not depend on the answer.
	Set object `json:"set,omitempty"`
	// Keep passes on every field of the answer.
	Keep bool `json:"keep,omitempty"`
	// Take names the fields of the reply and where in the answer each comes from.
	Take map[string]string `json:"take,omitempty"`
	// Whole is the field that holds the answer itself.
	Whole string `json:"whole,omitempty"`
	// Group puts the results into `data` under this name.
	Group string `json:"group,omitempty"`
	// Groups puts multi-group search results into `data` under each requested name.
	Groups []string `json:"groups,omitempty"`
	// ImagePositions adds 1-based position numbers to each image result.
	ImagePositions bool `json:"imagePositions,omitempty"`
	// Results adds fields to each result, each from the first of these fields that has text.
	Results map[string][]string `json:"results,omitempty"`
	// Seconds is the field for the time the call took.
	Seconds string `json:"seconds,omitempty"`
	// Status renames the state of a job.
	Status map[string]string `json:"status,omitempty"`
}

type route struct {
	method, path string // a path that ends in "/" is followed by an ID
	action       string
	// readsPages marks the routes that read pages, where session cookies are refused.
	readsPages bool
}

var firecrawlRoutes = []route{
	{"POST", "/scrape", "scrape", true},
	{"POST", "/map", "map", true},
	{"POST", "/crawl/params-preview", "crawl_preview", false},
	{"POST", "/crawl", "crawl", true},
	{"GET", "/crawl/", "crawl_status", false},
	{"DELETE", "/crawl/", "crawl_cancel", false},
	{"POST", "/batch/scrape", "batch", true},
	{"GET", "/batch/scrape/", "batch_status", false},
	{"DELETE", "/batch/scrape/", "batch_cancel", false},
	{"POST", "/search", "search", true},
	{"POST", "/extract", "extract", true},
	{"POST", "/agent", "agent", true},
	{"GET", "/agent/", "agent_status", false},
	{"DELETE", "/agent/", "agent_cancel", false},
}

var tavilyRoutes = []route{
	{"POST", "/search", "search", true},
	{"POST", "/extract", "extract", true},
	{"POST", "/map", "map", true},
}

// surface splits a path into the service it belongs to and the rest.
func surface(path string) (prefix, rest string, isTavily, ok bool) {
	for _, prefix := range []string{"/v2", "/compat/firecrawl/v2", "/compat/tavily"} {
		if rest, found := strings.CutPrefix(path, prefix); found && strings.HasPrefix(rest, "/") {
			return prefix, rest, prefix == "/compat/tavily", true
		}
	}
	return "", "", false, false
}

// PolicyPath is the /v1 path whose access rules count for a request, or "" if none do. The compatible addresses follow the
// rules of the /v1 route that they stand for.
func PolicyPath(path string) string {
	if path == "/v1" || strings.HasPrefix(path, "/v1/") {
		return path
	}
	if _, rest, _, ok := surface(path); ok {
		return "/v1" + rest
	}
	return ""
}

// TakesKeyInBody reports whether a call may carry its key in the body, as Tavily's clients send it.
func TakesKeyInBody(method, path string) bool {
	_, _, isTavily, _ := surface(path)
	return isTavily && method == "POST"
}

// BodyKey is the key in the body of a Tavily call.
func BodyKey(body []byte) string {
	var sent struct {
		Key string `json:"api_key"`
	}
	if json.Unmarshal(body, &sent) != nil {
		return ""
	}
	key := strings.TrimSpace(sent.Key)
	if strings.ContainsAny(key, " \t\r\n") {
		return ""
	}
	return key
}

// Open decides what a call gets. ok is false when the path belongs to neither service.
func Open(r Request, body []byte) (plan Plan, ok bool) {
	prefix, rest, isTavily, ok := surface(r.Path)
	if !ok {
		return Plan{}, false
	}
	isMember := callerinput.IsPrivate(nil, r.UserID)
	refuse := func(status int, code string) Plan {
		return Plan{Private: isMember, Refusal: refusal(object{"success": false, "error": code}, status, isMember)}
	}
	found, id, isKnown := find(r.Method, rest, isTavily)

	needed := scopeFetch
	if found.action == "search" {
		needed = scopeRead
	}
	denied := refuse(403, "insufficient_scope")
	denied.Refusal.Scope = needed
	if r.Scopes == nil {
		denied = refuse(401, "unauthorized")
	}
	isAllowed := has(r.Scopes, needed) || has(r.Scopes, scopeFetch)
	isShortOfScopes := r.Scopes != nil
	if !isAllowed && (isShortOfScopes || !TakesKeyInBody(r.Method, r.Path)) {
		return denied, true
	}

	payload := object{}
	if r.Method == "POST" {
		if r.BodyProblem == "too_large" {
			return refuse(413, "too_large"), true
		}
		if r.BodyProblem != "" || json.Unmarshal(body, &payload) != nil || payload == nil {
			return refuse(400, "bad_json"), true
		}
	}
	if !isAllowed {
		if plan.Key = BodyKey(body); plan.Key == "" {
			return denied, true
		}
		plan.WrongKey = denied.Refusal
	}
	delete(payload, "api_key")
	if !isKnown {
		plan.Refusal = refuse(404, "not_found").Refusal
		return plan, true
	}
	if plan.ID, ok = decodeID(id); !ok {
		plan.Refusal = refuse(400, "bad_request").Refusal
		return plan, true
	}
	plan.Private = callerinput.IsPrivate(payload, r.UserID)
	if found.readsPages && (r.HasCookie || callerinput.HasCookies(payload)) {
		plan.Refusal = refusal(callerinput.CookiesRefused(plan.Private), 400, plan.Private)
		return plan, true
	}
	plan.Action, plan.Payload = found.action, payload
	if isTavily {
		plan.Source = "compat:tavily:" + found.action
	} else {
		plan.Source = "compat:firecrawl:" + found.action
	}
	plan.Offset, plan.Limit = paging(r.Query)
	if isTavily {
		plan.forTavily()
	} else {
		plan.forFirecrawl(prefix, strings.Contains(strings.ToLower(r.Accept), "text/event-stream"))
	}
	return plan, true
}

func refusal(body object, status int, isPrivate bool) *Refusal {
	if isPrivate {
		body["visibility"] = "private"
	}
	return &Refusal{Status: status, Body: body, Private: isPrivate}
}

// find returns the route of a path. Its ID still has its escapes.
func find(method, rest string, isTavily bool) (found route, id string, ok bool) {
	routes := firecrawlRoutes
	if isTavily {
		routes = tavilyRoutes
	}
	for _, candidate := range routes {
		if candidate.method != method {
			continue
		}
		if rest == candidate.path {
			return candidate, "", !strings.HasSuffix(rest, "/")
		}
		id, isUnder := strings.CutPrefix(rest, candidate.path)
		if !isUnder || !strings.HasSuffix(candidate.path, "/") || id == "params-preview" {
			continue
		}
		if run, isTrace := strings.CutSuffix(id, "/trace"); isTrace && candidate.action == "agent_status" {
			candidate.action, id = "agent_trace", run
		}
		if id != "" && !strings.Contains(id, "/") {
			return candidate, id, true
		}
	}
	return route{}, "", false
}

func decodeID(escaped string) (string, bool) {
	id, err := url.PathUnescape(escaped)
	if err != nil || strings.ToValidUTF8(id, "") != id {
		return "", false
	}
	if id == "" {
		return "", true
	}
	if id == "." || id == ".." || strings.ContainsFunc(id, func(r rune) bool { return r == '/' || r == '\\' || r < 0x20 || r == 0x7f }) {
		return "", false
	}
	return id, true
}

func paging(query string) (offset, limit int) {
	values, _ := url.ParseQuery(strings.TrimPrefix(query, "?"))
	limit = 25
	if n, err := strconv.Atoi(values.Get("offset")); err == nil {
		offset = max(0, n)
	}
	if n, err := strconv.Atoi(values.Get("limit")); err == nil {
		limit = n
	}
	return offset, limit
}

func (p *Plan) forFirecrawl(prefix string, wantsStream bool) {
	p.Good = Shape{Set: object{"success": true}, Keep: true}
	p.Failed = Shape{Set: object{"success": false}, Keep: true}
	jobStatus := map[string]string{"queued": "scraping", "running": "scraping", "processing": "scraping"}
	switch p.Action {
	case "scrape":
		if age, isNumber := p.Payload["maxAge"].(float64); isNumber {
			p.Payload["maxAgeMs"] = age
		}
		p.Good = Shape{Set: object{"success": true}, Whole: "data"}
	case "map":
		p.Good = Shape{Set: object{"success": true}, Take: same("links", "entries")}
	case "crawl":
		p.Address = prefix + "/crawl/"
		p.Good = Shape{Set: object{"success": true}, Take: same("id", "url")}
	case "batch":
		p.Address = prefix + "/batch/scrape/"
		p.Good = Shape{Set: object{"success": true}, Take: same("id", "url", "invalidURLs")}
		if p.Payload["sync"] == true {
			maps.Copy(p.Good.Take, same("status", "total", "completed", "data"))
		}
	case "crawl_status", "batch_status":
		p.Good.Status = jobStatus
	case "crawl_cancel":
		p.Good = Shape{Set: object{"success": true, "status": "cancelled"}}
	case "batch_cancel":
		p.Good = Shape{Set: object{"success": true, "status": "cancelled", "message": "Batch scrape job cancelled"}}
	case "agent_cancel":
		p.Good = Shape{Set: object{"success": true}}
	case "search":
		// Firecrawl names kinds of results where this hub names search providers.
		groups := websearch.RequestedSourceGroups(p.Payload["sources"])
		topicStr, _ := p.Payload["topic"].(string)
		searchTypeStr, _ := p.Payload["searchType"].(string)
		isImages := isCompatImageToken(topicStr) || isCompatImageToken(searchTypeStr) || (len(groups) == 1 && groups[0] == "images")
		isNews := strings.EqualFold(strings.TrimSpace(topicStr), "news") || (len(groups) == 1 && groups[0] == "news")
		if len(groups) > 1 {
			groupsAny := make([]any, len(groups))
			for i, g := range groups {
				groupsAny[i] = g
			}
			p.Payload["sources"] = groupsAny
			p.Good.Groups = groups
			p.Good.ImagePositions = slices.Contains(groups, "images")
		} else if isImages {
			p.Payload["searchType"] = "images"
			p.Good.Group = "images"
			p.Good.ImagePositions = true
			delete(p.Payload, "sources")
		} else if isNews {
			p.Payload["topic"], p.Good.Group = "news", "news"
			delete(p.Payload, "sources")
		} else {
			p.Good.Group = "web"
			delete(p.Payload, "sources")
		}
		p.Good.Results = map[string][]string{
			"description": {"content", "snippet", "markdown"}, "snippet": {"content", "description"}, "markdown": {"rawContent"},
		}
	case "extract":
		if _, hasQuery := p.Payload["query"].(string); !hasQuery {
			if prompt, isText := p.Payload["prompt"].(string); isText {
				p.Payload["query"] = prompt
			}
		}
		p.Good.Whole = "data"
	case "agent":
		p.Good, p.Failed = Shape{Keep: true}, Shape{Set: object{"success": false}, Keep: true}
		// Firecrawl runs an agent in the background unless the call says otherwise.
		if p.Payload["async"] == nil && p.Payload["sync"] != true && p.Payload["stream"] != true && !wantsStream && p.Payload["zeroDataRetention"] != true {
			p.Payload["async"] = true
		}
	}
}

func (p *Plan) forTavily() {
	p.Good, p.Failed = Shape{Keep: true}, Shape{Keep: true}
	switch p.Action {
	case "search":
		if raw, isText := p.Payload["include_raw_content"].(string); isText {
			p.Payload["include_raw_content"] = raw != ""
		}
		p.Good.Seconds = "response_time"
		p.Good.Results = map[string][]string{"content": {"snippet", "description", "markdown"}, "raw_content": {"rawContent", "markdown"}}
	case "extract":
		if urls, isList := p.Payload["urls"].([]any); !isList || len(urls) == 0 {
			for _, field := range []string{"urls", "url"} {
				if one, _ := p.Payload[field].(string); strings.TrimSpace(one) != "" {
					p.Payload["urls"] = []any{one}
					break
				}
			}
		}
		// Tavily's clients read the text of each page, which this hub sends only when asked.
		if p.Payload["includeRawContent"] == nil {
			p.Payload["includeRawContent"] = true
		}
		p.Good = Shape{
			Take:    map[string]string{"results": "results", "failed_results": "failedResults"},
			Results: map[string][]string{"raw_content": {"rawContent"}},
			Seconds: "response_time",
		}
	case "map":
		if address, _ := p.Payload["url"].(string); strings.TrimSpace(address) == "" && p.Payload["base_url"] != nil {
			p.Payload["url"] = p.Payload["base_url"]
		}
		p.Good = Shape{Take: map[string]string{"base_url": "url", "results": "links"}, Seconds: "response_time"}
	}
}

func isCompatImageToken(s string) bool {
	t := strings.ToLower(strings.TrimSpace(s))
	return t == "images" || t == "image"
}

func withImagePositions(items []any) []any {
	out := make([]any, len(items))
	for i, item := range items {
		if m, ok := item.(object); ok {
			cp := maps.Clone(m)
			cp["position"] = i + 1
			out[i] = cp
		} else {
			out[i] = item
		}
	}
	return out
}

func same(fields ...string) map[string]string {
	out := make(map[string]string, len(fields))
	for _, field := range fields {
		out[field] = field
	}
	return out
}

func has(scopes []string, scope string) bool {
	for _, s := range scopes {
		if s == scope {
			return true
		}
	}
	return false
}

// Reply shapes an answer whose body is made of JSON values.
func (s Shape) Reply(answer object, seconds float64) object {
	out := object{}
	if s.Keep {
		maps.Copy(out, answer)
	}
	for field, from := range s.Take {
		if value, isThere := answer[from]; isThere {
			out[field] = value
		}
	}
	if s.Whole != "" {
		out[s.Whole] = answer
	}
	if results, isList := answer["results"].([]any); isList && s.Results != nil {
		out["results"] = s.resultsOf(results)
	}
	if len(s.Groups) > 0 {
		data := object{}
		for _, g := range s.Groups {
			var items []any
			if raw, ok := answer[g].([]any); ok {
				if s.Results != nil {
					items = s.resultsOf(raw)
				} else {
					items = raw
				}
			} else {
				items = []any{}
			}
			if g == "images" && s.ImagePositions {
				items = withImagePositions(items)
			}
			data[g] = items
		}
		out["data"] = data
	} else if s.Group != "" {
		groupItems := out["results"]
		if s.Group == "images" {
			if rawImgs, ok := answer["images"].([]any); ok {
				if s.Results != nil {
					groupItems = s.resultsOf(rawImgs)
				} else {
					groupItems = rawImgs
				}
			}
			if s.ImagePositions {
				if list, ok := groupItems.([]any); ok {
					groupItems = withImagePositions(list)
					if _, hasImages := out["images"]; hasImages {
						out["images"] = groupItems
					}
				}
			}
		}
		out["data"] = object{s.Group: groupItems}
	}
	if status, isText := out["status"].(string); isText && s.Status[status] != "" {
		out["status"] = s.Status[status]
	}
	if s.Seconds != "" {
		out[s.Seconds] = seconds
	}
	maps.Copy(out, s.Set)
	return out
}

func (s Shape) resultsOf(results []any) []any {
	out := make([]any, len(results))
	for i, result := range results {
		fields, isObject := result.(object)
		if !isObject {
			out[i] = result
			continue
		}
		fields = maps.Clone(fields)
		for field, sources := range s.Results {
			if text, _ := fields[field].(string); text != "" {
				continue
			}
			for _, source := range sources {
				if text, _ := result.(object)[source].(string); text != "" {
					fields[field] = text
					break
				}
			}
		}
		out[i] = fields
	}
	return out
}

// RouteMetaResult describes span naming and pre-auth body-read policy for a compatibility route.
type RouteMetaResult struct {
	Matched        bool   `json:"matched"`
	Span           string `json:"span,omitempty"`
	Compat         string `json:"compat,omitempty"`
	TakesKeyInBody bool   `json:"takesKeyInBody,omitempty"`
	ReadsBody      bool   `json:"readsBody,omitempty"`
	MaxBodyBytes   int    `json:"maxBodyBytes,omitempty"`
}

// RouteMeta inspects a path (and optional auth state) for Firecrawl v2 and Tavily compatibility routing.
func RouteMeta(method, path string, authOK bool, authErr string, scopes []string, maxCallBytes int) RouteMetaResult {
	_, rest, isTavily, ok := surface(path)
	if !ok {
		return RouteMetaResult{}
	}
	name, _, _ := strings.Cut(strings.TrimPrefix(rest, "/"), "/")
	span := "compat"
	switch name {
	case "scrape", "extract", "map", "crawl", "search", "agent":
		span = name
	case "batch":
		span = "batch_scrape"
	}
	compatAttr := "firecrawl_v2"
	if isTavily {
		compatAttr = "tavily"
	}
	takesKey := isTavily && method == "POST"
	mayHaveKeyInBody := takesKey && !authOK && authErr != "insufficient_scope"
	mayCrawl := authOK && (has(scopes, scopeRead) || has(scopes, scopeFetch))
	reads := method == "POST" && (mayCrawl || mayHaveKeyInBody)
	maxBytes := MaxUnauthBodyBytes
	if mayCrawl && maxCallBytes > 0 {
		maxBytes = maxCallBytes
	}
	return RouteMetaResult{
		Matched:        true,
		Span:           "edgefetch." + span,
		Compat:         compatAttr,
		TakesKeyInBody: takesKey,
		ReadsBody:      reads,
		MaxBodyBytes:   maxBytes,
	}
}

// NotFoundReply returns the standard 404 body for a missing compatibility resource.
func NotFoundReply(kind string) object {
	return object{"error": kind + "_not_found"}
}

// CrawlFinishSummary carries the completed crawl fields needed to build a compat crawl start reply.
type CrawlFinishSummary struct {
	Status       string `json:"status"`
	FetchedCount int    `json:"fetchedCount"`
	HTTPStatus   int    `json:"httpStatus,omitempty"`
	Error        string `json:"error,omitempty"`
}

// CrawlStartReply builds the compatibility reply after starting a crawl job.
func CrawlStartReply(origin, address, crawlID string, finished *CrawlFinishSummary) (int, object) {
	urlStr := origin + address + crawlID
	if finished != nil && finished.Status == "failed" && finished.FetchedCount == 0 {
		status := 502
		if finished.HTTPStatus == 503 {
			status = 503
		}
		body := object{
			"ok":     false,
			"error":  "crawl_failed",
			"id":     crawlID,
			"status": finished.Status,
			"url":    urlStr,
		}
		if finished.Error != "" {
			body["message"] = finished.Error
		}
		return status, body
	}
	return 200, object{"id": crawlID, "url": urlStr}
}

// BatchStatusReply builds the Firecrawl v2 batch status body.
func BatchStatusReply(status string, total, completed int, expiresAtMs int64, data, errs []any, visibility string) object {
	if data == nil {
		data = []any{}
	}
	body := object{
		"status":      status,
		"total":       total,
		"completed":   completed,
		"creditsUsed": 0,
		"expiresAt":   time.UnixMilli(expiresAtMs).UTC().Format("2006-01-02T15:04:05.000Z"),
		"data":        data,
	}
	if visibility != "" {
		body["visibility"] = visibility
	}
	if len(errs) > 0 {
		body["errors"] = errs
	}
	return body
}

// FormatResponse applies Shape.Reply and builds response headers and privacy visibility.
func FormatResponse(shape Shape, answer object, seconds float64, status int, isPrivate bool, retryAfter string) (object, map[string]string) {
	out := shape.Reply(answer, seconds)
	if isPrivate {
		out["visibility"] = "private"
	}
	headers := map[string]string{"cache-control": "no-store"}
	if isPrivate {
		headers["cache-control"] = "private, no-store"
	}
	wait := retryAfter
	if wait == "" && status == 429 {
		wait = "2"
	}
	if wait != "" {
		headers["retry-after"] = wait
	}
	return out, headers
}
