package agentloop

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
)

const (
	browserSessionTTLMs = 3 * 60 * 1000
	// pageFetchChars asks for nearly all of a page: pageFocus picks from it with the model's query and the request.
	pageFetchChars = 200_000
	// roundFetchChars is what the pages of one round share: the Worker hands them over in one WASM call, which takes
	// 4 MiB with the state of the run.
	roundFetchChars    = 600_000
	browserEvidence    = 12_000
	maxJobsShown       = 15
	maxLinksShown      = 40
	maxSearchHitsShown = 8
	artifactReadChars  = 65_536
)

// planWithMode turns a tool call of the model into a request for the host, or into its result when nothing has to be asked or
// the rules refuse it.
func (r *Research) planWithMode(tc LLMToolCall, allowBatchMCP bool) (*ResearchCall, *ToolResultInput) {
	call := &ResearchCall{Tool: tc.Name, KeepNothing: r.private()}
	args := tc.Arguments
	refuse := func(body map[string]any) (*ResearchCall, *ToolResultInput) {
		return nil, &ToolResultInput{ToolName: tc.Name, Content: compactJSON(body)}
	}
	outside := map[string]any{"error": "url_outside_strict_constraint", "allowedUrls": r.In.SeedURLs}
	privateRestricted := func() (*ResearchCall, *ToolResultInput) {
		return refuse(map[string]any{
			"error":   "egress_restricted_after_private_read",
			"message": "Arbitrary URL fetches and external searches are disabled after private collection, artifact, or MCP data has been read; only seed URLs or exact URLs discovered earlier in this run may be fetched.",
		})
	}
	checkTarget := func(target string) (*ResearchCall, *ToolResultInput) {
		if !IsURLAllowedByConstraint(target, r.In.SeedURLs, r.In.StrictConstrainToURLs) {
			return refuse(outside)
		}
		if r.TouchedPrivateData && !r.isAllowedAfterPrivateRead(target) {
			return privateRestricted()
		}
		return nil, nil
	}

	switch tc.Name {
	case "find_extractors":
		return nil, r.findExtractors(args)

	case "web_search":
		if r.In.StrictConstrainToURLs {
			return refuse(map[string]any{"error": "strictConstrainToURLs is active; web_search is disabled."})
		}
		if r.TouchedPrivateData {
			return privateRestricted()
		}
		query := r.queryOr(args)
		if r.In.SafeSearch {
			query += " -nsfw -adult"
		}
		call.Op, call.Payload = "search", map[string]any{"query": query, "max_results": intArg(args, "maxResults", 6, 1, 10)}
		if r.In.Country != "" {
			call.Payload["country"] = r.In.Country
		}
		if len(r.In.Languages) > 0 {
			call.Payload["language"] = r.In.Languages[0]
		}

	case "search_jobs":
		if r.In.StrictConstrainToURLs {
			return refuse(map[string]any{"error": "strictConstrainToURLs is active; search_jobs is disabled."})
		}
		if r.TouchedPrivateData {
			return privateRestricted()
		}
		if r.pageBudgetSpent() {
			return refuse(pageBudgetError)
		}
		call.Op, call.Payload = "jobs", map[string]any{}
		for _, k := range []string{"query", "company", "domains", "remote"} {
			if v, has := args[k]; has {
				call.Payload[k] = v
			}
		}

	case "map_site":
		target := stringArg(args, "url")
		if _, ref := checkTarget(target); ref != nil {
			return nil, ref
		}
		call.Op, call.Payload = "map", map[string]any{"url": target, "limit": intArg(args, "limit", 30, 1, 60)}
		if s := stringArg(args, "search"); s != "" {
			call.Payload["search"] = s
		}

	case "scrape_url":
		target := stringArg(args, "url")
		if _, ref := checkTarget(target); ref != nil {
			return nil, ref
		}
		if r.pageBudgetSpent() {
			return refuse(pageBudgetError)
		}
		call.Op, call.Query, call.KeepNothing = "scrape", stringArg(args, "query"), r.private()
		call.Payload = map[string]any{"url": target, "formats": []any{"markdown"}, "maxChars": pageFetchChars}
		if r.In.Schema != nil {
			call.Payload["formats"] = []any{"markdown", map[string]any{"type": "json", "schema": r.In.Schema}}
		}
		if mode := stringArg(args, "renderMode"); mode != "" {
			call.Payload["renderMode"] = mode
		}
		if r.TouchedPrivateData {
			call.Query = ""
			call.Payload["renderMode"] = "off"
			if r.TouchedNonMCPPrivate {
				call.OnlyServers = &[]string{}
			} else if len(r.MCPServersRead) > 0 {
				only := append([]string{}, r.MCPServersRead...)
				call.OnlyServers = &only
			}
		}
		if len(r.In.Languages) > 0 {
			call.Payload["headers"] = map[string]any{"Accept-Language": strings.Join(r.In.Languages, ", ")}
		}
		if r.private() {
			call.Payload["ephemeral"] = true
		}

	case "interact_browser":
		target := stringArg(args, "url")
		if r.Session != nil && r.now >= r.Session.ExpiresAt {
			r.closeSession()
		}
		if target == "" && r.Session == nil {
			return refuse(map[string]any{"error": "missing_url", "message": "url is required on the first interact_browser call."})
		}
		if target != "" {
			if _, ref := checkTarget(target); ref != nil {
				return nil, ref
			}
		}
		if r.pageBudgetSpent() {
			return refuse(pageBudgetError)
		}
		actions, _ := args["actions"].([]any)
		if r.TouchedPrivateData {
			for _, item := range actions {
				m, ok := item.(map[string]any)
				if !ok || m == nil {
					continue
				}
				// A page sees where the pointer is, how far it scrolled and how long nothing happened, so each
				// action on it can carry data out. Only opening a page the run already knew stays allowed.
				kind := strings.ToLower(strings.TrimSpace(stringArg(m, "type")))
				if kind != "navigate" && kind != "goto" {
					return privateRestricted()
				}
				if !r.isAllowedAfterPrivateRead(stringArg(m, "url")) {
					return privateRestricted()
				}
			}
		}
		safeActions := FilterSafeAgentBrowserActions(actions)
		call.Op, call.Payload = "interact", map[string]any{
			"keepSession": true, "actions": safeActions, "formats": []any{"markdown"},
		}
		if r.Session != nil {
			call.Payload["sessionId"] = r.Session.ID
		}
		// Opening the same page again would invalidate the element numbers the model has.
		if target != "" && (r.Session == nil || target != r.Session.URL) {
			call.Payload["url"] = target
		}

	case "read_artifact", "search_artifact":
		id := strings.ToLower(stringArg(args, "artifactId", "blobSha256"))
		switch {
		case r.In.ZeroDataRetention:
			return refuse(map[string]any{"ok": false, "error": "zdr_active"})
		case !r.In.HasArtifacts:
			return refuse(map[string]any{"ok": false, "error": "artifacts_not_configured"})
		case r.In.StrictConstrainToURLs && !slices.Contains(r.Artifacts, artifactKey(id)):
			return refuse(map[string]any{"ok": false, "status": 403, "error": "artifact_out_of_scope"})
		}
		if !slices.Contains(r.Artifacts, artifactKey(id)) {
			r.TouchedNonMCPPrivate = true
			r.touchPrivateData()
			call.KeepNothing = true
		}
		call.Op, call.Payload = tc.Name, map[string]any{}
		if tc.Name == "search_artifact" {
			for _, k := range []string{"text", "pattern", "filter", "context", "limit", "cursor"} {
				if v, has := args[k]; has {
					call.Payload[k] = v
				}
			}
		} else {
			call.Payload["offset"] = intArg(args, "offset", 0, 0, math.MaxInt32)
			call.Payload["limit"] = intArg(args, "limit", artifactReadChars, 1, artifactReadChars)
		}
		call.Payload["artifactId"] = id
		if f := stringArg(args, "format"); f == "raw" || f == "markdown" {
			call.Payload["format"] = f
		}

	case "search_collection":
		if r.In.StrictConstrainToURLs {
			return refuse(map[string]any{"error": "strictConstrainToURLs is active; search_collection is disabled."})
		}
		if !r.In.HasSearchCollection {
			return refuse(map[string]any{"error": "unknown_tool"})
		}
		r.TouchedNonMCPPrivate = true
		r.touchPrivateData()
		call.KeepNothing = true
		collection := stringArg(args, "collectionId")
		if collection == "" {
			collection = "default"
		}
		call.Op, call.Payload = "search_collection", map[string]any{"query": r.queryOr(args), "collectionId": collection, "limit": 8}
		if stringArg(args, "visibility") == "private" {
			call.Payload["visibility"] = "private"
		}

	default:
		server, tool, direct := strings.Cut(strings.TrimPrefix(tc.Name, "mcp__"), "__")
		direct = direct && strings.HasPrefix(tc.Name, "mcp__")
		switch {
		case tc.Name != "query_mcp" && !strings.HasPrefix(tc.Name, "mcp__"):
			return refuse(map[string]any{"error": "unknown_tool"})
		case len(r.In.ConnectedMCPs) == 0:
			return refuse(map[string]any{
				"error": "mcp_not_enabled_for_run", "message": "Connected MCP servers were not explicitly enabled via mcpServers for this agent run.",
			})
		case direct && mcpfed.IsValidMCPConnectorSlug(server) && mcpfed.IsSafeMCPIdentifier(tool) && !strings.Contains(tool, "__"):
			args = map[string]any{"action": "call_tool", "server": server, "tool": tool, "arguments": args}
		case tc.Name != "query_mcp":
			return refuse(map[string]any{"error": "invalid_tool_identifier", "message": "Invalid or ambiguous composite MCP tool identifier."})
		}
		if r.TouchedPrivateData && !allowBatchMCP {
			return privateRestricted()
		}
		if len(r.MCPServersRead) > 0 && stringArg(args, "action") != "list_connected" &&
			!slices.Contains(r.MCPServersRead, r.connectedServerID(stringArg(args, "server"))) {
			return refuse(map[string]any{
				"error":   "mcp_server_restricted_after_private_read",
				"message": "This run holds data of a connected MCP server; only that server may be called from here on, so that its data does not reach another server.",
			})
		}
		call.Op, call.Tool, call.Payload = "query_mcp", "query_mcp", map[string]any{}
		for _, k := range []string{"action", "server", "tool", "arguments"} {
			if v, has := args[k]; has {
				call.Payload[k] = v
			}
		}
	}

	if call.Op == "scrape" || call.Op == "interact" || call.Op == "jobs" {
		r.Record.PagesRead++
	}
	if r.private() && call.Op != "query_mcp" {
		call.Payload["visibility"] = "private"
		if call.Op == "scrape" || call.Op == "map" || call.Op == "interact" || call.Op == "jobs" || call.Op == "search" {
			call.Payload["ephemeral"] = true
		}
	}
	return call, nil
}

var pageBudgetError = map[string]any{"error": "maxPages budget reached"}

// pageBudgetSpent reports whether a page the run asks for is over its budget, which ends the reading.
func (r *Research) pageBudgetSpent() bool {
	if r.Record.PagesRead < r.Record.MaxPages {
		return false
	}
	r.HitBudget = true
	return true
}

func (r *Research) allowed(target string) bool {
	if !IsURLAllowedByConstraint(target, r.In.SeedURLs, r.In.StrictConstrainToURLs) {
		return false
	}
	if r.TouchedPrivateData {
		return r.isAllowedAfterPrivateRead(target)
	}
	return true
}

func (r *Research) queryOr(args map[string]any) string {
	if q := stringArg(args, "query"); q != "" {
		return q
	}
	return r.In.Prompt
}

func (r *Research) findExtractors(args map[string]any) *ToolResultInput {
	query, category := r.queryOr(args), stringArg(args, "category")
	matches := FindRelevantAdapters(FindRelevantAdaptersInput{Query: query, Category: category, Limit: 10})
	ids := make([]string, len(matches))
	for i, m := range matches {
		ids[i] = m.ID
		r.routeCandidate(m.ID)
	}
	input := map[string]any{"query": query}
	if category != "" {
		input["category"] = category
	}
	r.span(AgentTraceSpan{Kind: "router", Name: "find_extractors", Status: "ok", StartedAt: r.now, Input: input, OutputPreview: ids})
	return &ToolResultInput{ToolName: "find_extractors", OK: true, Content: indentedJSON(map[string]any{"matches": matches})}
}

// read turns the host's reply to a call into what the model sees, and keeps its evidence and sources.
func (r *Research) read(tc LLMToolCall, call ResearchCall, reply ResearchReply) ToolResultInput {
	out := ToolResultInput{ToolName: tc.Name, OK: reply.Status == 200 && reply.Body["ok"] != false}
	input, preview := map[string]any{}, map[string]any{}
	if reply.MCP != nil {
		return r.readMCP(out, call, reply)
	}
	switch call.Op {
	case "search":
		out.Content = r.readSearch(reply.Body, preview)
		input["query"] = call.Payload["query"]
	case "jobs":
		out.Content = r.readJobs(reply.Body, preview)
		for _, k := range []string{"query", "company", "domains", "remote"} {
			if v, has := call.Payload[k]; has {
				input[k] = v
			}
		}
	case "map":
		var links []any
		for _, l := range anySlice(reply.Body["links"]) {
			if s, ok := l.(string); ok && r.allowed(s) {
				links = append(links, s)
				r.rememberPublicURL(s)
			}
		}
		out.Content = indentedJSON(map[string]any{"url": call.Payload["url"], "links": links[:min(maxLinksShown, len(links))]})
		input["url"], input["search"] = call.Payload["url"], call.Payload["search"]
		preview["total"], preview["sample"] = len(links), links[:min(8, len(links))]
	case "scrape":
		input["url"] = call.Payload["url"]
		r.readPage(&out, call, reply, input, preview)
	case "interact":
		opened := stringArg(tc.Arguments, "url")
		if opened != "" {
			input["url"] = opened
		}
		_, input["resumed"] = call.Payload["sessionId"]
		if !r.readBrowser(&out, opened, reply, preview) {
			return out
		}
	case "read_artifact":
		input["artifactId"], input["offset"] = call.Payload["artifactId"], call.Payload["offset"]
		r.readStored(&out, reply, preview)
	case "search_artifact":
		input["artifactId"] = call.Payload["artifactId"]
		r.readMatches(&out, call, reply, preview)
	case "search_collection":
		hits := anySlice(reply.Body["hits"])
		out.Content = sliceRunesMax(indentedJSON(hits), 6000)
		if !out.OK {
			out.Content = compactJSON(reply.Body)
		}
		input["collectionId"], input["query"] = call.Payload["collectionId"], call.Payload["query"]
		preview["hitCount"] = len(hits)
	}
	r.traceCall(call.Tool, out.OK, reply, input, preview)
	return out
}

func (r *Research) traceCall(tool string, ok bool, reply ResearchReply, input, preview map[string]any) {
	r.span(AgentTraceSpan{
		Kind: "tool_call", Name: tool, Status: okStatus(ok), StartedAt: reply.StartedAt, DurationMs: reply.DurationMs, Input: input, OutputPreview: preview,
	})
}

func (r *Research) readMCP(out ToolResultInput, call ResearchCall, reply ResearchReply) ToolResultInput {
	a := reply.MCP
	out.OK, out.Content = a.OK, a.Text
	if a.Touched {
		r.touchMCP()
		r.noteServerRead(call, a)
	}
	if a.Source != nil {
		r.addSource(*a.Source)
	}
	if a.Evidence != nil {
		e := *a.Evidence
		e.FromMCP = true
		r.Evidence = append(r.Evidence, e)
	}
	if a.Preview != nil {
		r.traceCall(call.Tool, a.OK, reply, a.Input, a.Preview)
	}
	return out
}

type searchHit struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"snippet,omitempty"`
}

func (r *Research) readSearch(body, preview map[string]any) string {
	hits := []searchHit{}
	var urls []string
	for _, item := range anySlice(body["results"]) {
		m, _ := item.(map[string]any)
		h := searchHit{Title: stringArg(m, "title"), URL: stringArg(m, "url"), Snippet: sliceRunesMax(stringArg(m, "content", "snippet"), 360)}
		hits = append(hits, h)
		if h.URL != "" {
			urls = append(urls, h.URL)
			r.rememberPublicURL(h.URL)
		}
	}
	for _, m := range FindRelevantAdapters(FindRelevantAdaptersInput{Query: r.In.Prompt, URLs: urls, Limit: 5, Routing: true}) {
		r.routeCandidate(m.ID)
	}
	preview["resultCount"], preview["topUrls"] = len(hits), urls[:min(5, len(urls))]
	if r.In.LLM == nil {
		r.queuePages(urls[:min(4, len(urls))])
	}
	return indentedJSON(hits[:min(maxSearchHitsShown, len(hits))])
}

func (r *Research) readJobs(body, preview map[string]any) string {
	jobs := anySlice(body["jobs"])
	shown := jobs[:min(maxJobsShown, len(jobs))]
	for _, item := range shown {
		j, _ := item.(map[string]any)
		r.addSource(AgentSourceRef{URL: stringArg(j, "url"), Title: stringArg(j, "title"), Via: "jobs", ExtractorID: stringArg(j, "source")})
	}
	text := indentedJSON(map[string]any{"count": len(jobs), "jobs": shown})
	r.Evidence = append(r.Evidence, AgentEvidenceItem{URL: "edgefetch://jobs", Title: "Structured ATS Jobs", Markdown: text})
	preview["count"] = len(jobs)
	return sliceRunesMax(text, 8000)
}

func (r *Research) readPage(out *ToolResultInput, call ResearchCall, reply ResearchReply, input, preview map[string]any) {
	target, _ := call.Payload["url"].(string)
	body := reply.Body
	if final := stringArg(body, "finalUrl", "url"); final != "" && !r.allowed(final) {
		out.OK, out.Content = false, compactJSON(map[string]any{"error": "url_outside_strict_constraint", "allowedUrls": r.In.SeedURLs})
		return
	}
	r.rememberPublicURL(target)
	if final := stringArg(body, "finalUrl", "url"); final != "" {
		r.rememberPublicURL(final)
	}
	page := stringArg(body, "markdown")
	title, adapter := pageTitle(body), stringArg(body, "extractorId")
	preview["status"], preview["chars"] = reply.Status, utf8.RuneCountInString(page)
	if title != "" {
		preview["title"] = title
	}
	if p := body["problem"]; p != nil {
		preview["problem"] = p
	}
	if call.Query != "" {
		input["query"] = call.Query
	}
	if adapter != "" {
		input["extractorId"] = adapter
	}
	if !out.OK {
		failure := map[string]any{"ok": false, "status": reply.Status}
		for _, k := range []string{"error", "message", "problem", "blocked"} {
			if v := body[k]; v != nil {
				failure[k] = v
			}
		}
		out.Content = compactJSON(failure)
		return
	}

	focus := pageFocus{markdown: page, focus: focusQuery(call.Query, r.In.Prompt)}
	if page != "" {
		evidence, _ := focus.view(pageEvidenceChars)
		data, _ := body["json"].(map[string]any)
		r.addSource(AgentSourceRef{URL: target, Title: title, Via: reply.Via, ExtractorID: adapter})
		r.Evidence = append(r.Evidence, AgentEvidenceItem{URL: target, Title: title, Markdown: evidence, JSON: data})
	}

	header := "URL: " + target
	if title != "" {
		header += "\nTitle: " + title
	}
	if adapter != "" {
		header += "\nAdapter: " + adapter
	}
	header += "\n\n"
	if id := stringArg(body, "markdownArtifactId", "artifactId"); id != "" && !r.private() {
		out.ArtifactID = id
		r.Artifacts = append(r.Artifacts, artifactKey(id))
		preview["artifactId"] = id
	}
	// Without a query of its own the model reads a stored page from the top: the cut then names the offset to read on.
	view, focused := focus.view(pageViewChars)
	if !focused || (out.ArtifactID != "" && call.Query == "") {
		out.Content = header + page
		out.OffsetUnit, out.ContentPrefixBytes = r.offsets(header)
		return
	}
	preview["focused"] = true
	out.Content = header + view
}

// offsets returns the host's offset unit and the length of a header in it.
func (r *Research) offsets(header string) (unit string, length int) {
	if r.In.UTF16 {
		return "utf16", utf16CodeUnitLen(header)
	}
	return "", len(header)
}

// readBrowser reports false when the browser left the allowed URLs: nothing of that page may be seen or traced.
func (r *Research) readBrowser(out *ToolResultInput, opened string, reply ResearchReply, preview map[string]any) bool {
	body := reply.Body
	final := stringArg(body, "finalUrl")
	if final == "" {
		final = opened
	}
	if final == "" && r.Session != nil {
		final = r.Session.URL
	}
	r.adoptSession(stringArg(body, "sessionId"), final)
	if final != "" && !r.allowed(final) {
		r.closeSession()
		out.OK, out.Content = false, compactJSON(map[string]any{"error": "url_outside_strict_constraint", "allowedUrls": r.In.SeedURLs})
		return false
	}
	page := stringArg(body, "markdown")
	preview["status"], preview["chars"] = reply.Status, utf8.RuneCountInString(page)
	if !out.OK {
		out.Content = compactJSON(body)
		return true
	}
	if page != "" && final != "" {
		title := pageTitle(body)
		r.addSource(AgentSourceRef{URL: final, Title: title, Via: reply.Via})
		r.Evidence = append(r.Evidence, AgentEvidenceItem{URL: final, Title: title, Markdown: sliceRunesMax(page, browserEvidence)})
	}
	var results []map[string]any
	for _, a := range anySlice(body["actions"]) {
		if m, ok := a.(map[string]any); ok {
			results = append(results, m)
		}
	}
	out.Content = FormatAgentInteractSummary(page, results)
	return true
}

func (r *Research) adoptSession(id, at string) {
	if id == "" {
		return
	}
	if r.Session != nil && r.Session.ID != id {
		r.closeSession()
	}
	r.Session = &browserSession{ID: id, URL: at, ExpiresAt: r.now + browserSessionTTLMs}
}

// adoptSessions takes over browser sessions from replies that came too late to be read, so that they get closed.
func (r *Research) adoptSessions(replies []ResearchReply) {
	for _, reply := range replies {
		r.adoptSession(stringArg(reply.Body, "sessionId"), "")
	}
}

func (r *Research) closeSession() {
	if r.Session == nil {
		return
	}
	payload := map[string]any{"sessionId": r.Session.ID, "closeSession": true}
	if r.private() {
		payload["visibility"] = "private"
		payload["ephemeral"] = true
	}
	r.action.Close = append(r.action.Close, ResearchCall{Op: "interact", Tool: "interact_browser", Payload: payload, KeepNothing: r.private()})
	r.Session = nil
}

func (r *Research) readStored(out *ToolResultInput, reply ResearchReply, preview map[string]any) {
	body := reply.Body
	if !out.OK {
		out.Content = storedFailure(reply, preview)
		return
	}
	content, offset := rawString(body, "content"), intArg(body, "offset", 0, 0, math.MaxInt)
	out.Content, out.ArtifactID, out.ArtifactBaseOffset = content, stringArg(body, "artifactId", "blobSha256"), offset
	out.OffsetUnit, _ = r.offsets("")
	if content != "" {
		r.Evidence = append(r.Evidence, AgentEvidenceItem{
			URL: "artifact://" + out.ArtifactID, Title: fmt.Sprintf("Artifact slice @%d", offset), Markdown: sliceRunesMax(content, pageEvidenceChars),
		})
	}
	preview["offset"], preview["chars"], preview["hasMore"] = offset, utf8.RuneCountInString(content), body["nextOffset"] != nil
}

func (r *Research) readMatches(out *ToolResultInput, call ResearchCall, reply ResearchReply, preview map[string]any) {
	if !out.OK {
		out.Content = storedFailure(reply, preview)
		return
	}
	var texts []string
	for _, item := range anySlice(reply.Body["matches"]) {
		m, _ := item.(map[string]any)
		texts = append(texts, rawString(m, "text"))
	}
	if len(texts) > 0 {
		r.Evidence = append(r.Evidence, AgentEvidenceItem{
			URL: fmt.Sprintf("artifact://%v", call.Payload["artifactId"]), Title: "Artifact search matches",
			Markdown: sliceRunesMax(strings.Join(texts, "\n\n"), pageEvidenceChars),
		})
	}
	preview["matches"], preview["totalMatches"] = len(texts), reply.Body["totalMatches"]
	out.Content = compactJSON(reply.Body)
}

func storedFailure(reply ResearchReply, preview map[string]any) string {
	failure := map[string]any{"ok": false, "status": reply.Status, "error": reply.Body["error"]}
	if m := stringArg(reply.Body, "message"); m != "" {
		failure["message"] = m
	}
	preview["status"], preview["error"] = reply.Status, reply.Body["error"]
	return compactJSON(failure)
}

// artifactKey is an artifact ID without the md: prefix: a page's Markdown and its source are the same page.
func artifactKey(id string) string {
	return strings.TrimPrefix(strings.ToLower(strings.TrimSpace(id)), "md:")
}

func pageTitle(body map[string]any) string {
	meta, _ := body["metadata"].(map[string]any)
	if t := stringArg(meta, "title"); t != "" {
		return t
	}
	return stringArg(body, "title")
}

func rawString(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return s
}

// stringArg returns the first of keys that holds text, trimmed.
func stringArg(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s := strings.TrimSpace(rawString(m, k)); s != "" {
			return s
		}
	}
	return ""
}

func clampFloatToInt(f float64, def, lowest, highest int) int {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return def
	}
	floored := math.Floor(f)
	if floored <= float64(lowest) {
		return lowest
	}
	hiF := float64(highest)
	if highest == math.MaxInt || hiF >= 0x1p63 {
		if floored >= hiF || floored > math.Nextafter(hiF, 0) {
			return highest
		}
	} else if floored >= hiF {
		return highest
	}
	n := int(floored)
	if n < lowest {
		return lowest
	}
	if n > highest {
		return highest
	}
	return n
}

func intArg(m map[string]any, key string, def, lowest, highest int) int {
	f, ok := toFloat64(m[key])
	if !ok {
		return def
	}
	return clampFloatToInt(f, def, lowest, highest)
}

func anySlice(v any) []any {
	s, _ := v.([]any)
	return s
}

func compactJSON(v any) string {
	s, err := marshalCompactJSONNoEscape(v)
	if err != nil {
		return ""
	}
	return s
}

func indentedJSON(v any) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if enc.Encode(v) != nil {
		return ""
	}
	return strings.TrimRight(buf.String(), "\n")
}
