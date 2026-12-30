// Package noderequest decides what of a caller's request a hub hands to one of its nodes, and what it does itself. The
// hub keeps the caller's keys, collections and language model to itself.
package noderequest

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/bartrumb/edgefetch/v2/internal/artifactset"
	"github.com/bartrumb/edgefetch/v2/internal/callerinput"
	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/fleet"
	"github.com/bartrumb/edgefetch/v2/internal/inlinebody"
	"github.com/bartrumb/edgefetch/v2/internal/jobs"
	"github.com/bartrumb/edgefetch/v2/internal/pagechange"
	"github.com/bartrumb/edgefetch/v2/internal/publichost"
	"github.com/bartrumb/edgefetch/v2/internal/storagekeys"
	"github.com/bartrumb/edgefetch/v2/internal/tenant"
	"github.com/bartrumb/edgefetch/v2/internal/weburl"
)

const (
	// MaxExtractURLs caps how many URLs /v1/extract inspects for official APIs.
	MaxExtractURLs = 20
	// MaxScrapeURLs caps how many URLs multi-URL /v1/scrape inspects for official APIs.
	MaxScrapeURLs = 15
	// SummaryMaxChars caps the Markdown prefix passed to the summary LLM.
	SummaryMaxChars = 32_768
)

// Caller is who asks, for which route.
type Caller struct {
	Path   string `json:"path"`
	UserID string `json:"userId"`
	// SelfHost is the hub's own host name, which no request may read. A node would not know it.
	SelfHost  string `json:"selfHost"`
	Principal string `json:"principal,omitempty"`
	HasBucket bool   `json:"hasBucket,omitempty"`
}

// Refusal is the answer to a request that no node gets.
type Refusal struct {
	Status     int            `json:"status"`
	Body       map[string]any `json:"body"`
	RetryAfter string         `json:"retryAfter,omitempty"`
}

// TooLargeRefusal is returned when a request exceeds the 4 MiB hub/node input ceiling.
var TooLargeRefusal = Refusal{
	Status: 413,
	Body:   map[string]any{"ok": false, "error": "payload_too_large", "message": "The request is over 4 MiB."},
}

// Plan is a request split between the hub and a node.
type Plan struct {
	Refusal *Refusal       `json:"refusal"`
	ForNode map[string]any `json:"forNode"`
	Private bool           `json:"private"`
	// Site is the node the request must go to, or "".
	Site string `json:"site"`
	// StickyHost is the canonical target hostname for /v1/scrape, /v1/extract, /v1/catalog, /v1/map, or /v1/crawl when
	// Site is empty, with a leading "www." stripped when a dot remains, so consecutive reads prefer the warm node.
	StickyHost string `json:"stickyHost,omitempty"`
	// KeepsSession is set when the request goes on in a browser session of that node.
	KeepsSession bool `json:"keepsSession"`
	NeedsBrowser bool `json:"needsBrowser"`
	// BrowserIfProblem is the problem of a fetch that sends the request on to a node with a browser, or "". Only reading
	// a page shows that it needs one, and any node may be the first to read it.
	BrowserIfProblem string `json:"browserIfProblem,omitempty"`
	// TakesCached is set when the caller takes an answer that was kept for a while.
	TakesCached bool `json:"takesCached"`

	// Envelope and routing flags computed from caller + payload so the Worker never duplicates them.
	ReadsPages         bool   `json:"readsPages"`
	PageURLs           []any  `json:"pageUrls,omitempty"`
	Principal          string `json:"principal,omitempty"`
	AllowsSearch       bool   `json:"allowsSearch"`
	NeedsRobotsBypass  bool   `json:"needsRobotsBypass"`
	LargeFilesMaxBytes int    `json:"largeFilesMaxBytes,omitempty"`
	LargeFilesOf       string `json:"largeFilesOf,omitempty"`
	PrivateScreenshots bool   `json:"privateScreenshots"`
	PrivateFetches     bool   `json:"privateFetches"`

	// What the hub adds to a node's answer.
	CollectionID string               `json:"collectionId,omitempty"`
	Changes      *pagechange.Tracking `json:"changes,omitempty"`
	Summary      bool                 `json:"summary"`
	JSON         *JSONFormat          `json:"json,omitempty"`
}

// JSONFormat asks a language model for fields of the page.
type JSONFormat struct {
	Prompt string         `json:"prompt,omitempty"`
	Schema map[string]any `json:"schema,omitempty"`
}

// notForNodes are the options that the hub has dealt with. The hub picks the node and has tried the caller's connected
// servers, and with `target` "agent" a node would look for nodes of its own.
var notForNodes = []string{"site", "target", "auth", "preferMcp", "useConnectedMcp", "allowedMcpTools", "apiKeys"}

// keyHeaders carry keys for the hub, not for the site.
var keyHeaders = []string{"x-edgefetch-api-keys", "x-data-gov-api-key"}

// canonicalStickyHost normalizes a hostname for sticky node affinity so apex and "www." variants
// of the same storefront (for example henryrose.com and www.henryrose.com) reuse the same warm node.
func canonicalStickyHost(rawHost string) string {
	h := strings.TrimRight(strings.ToLower(strings.TrimSpace(rawHost)), ".")
	if rest, ok := strings.CutPrefix(h, "www."); ok && strings.Contains(rest, ".") {
		return rest
	}
	return h
}

// Read splits a request. A request it refuses has only the refusal.
func Read(payload map[string]any, caller Caller) Plan {
	p := Plan{ForNode: map[string]any{}, Private: callerinput.IsPrivate(payload, caller.UserID)}
	if namesHost(payload, caller.SelfHost) {
		addrClass := publichost.AddressClass(caller.SelfHost, caller.SelfHost)
		if addrClass == "" {
			addrClass = "self"
		}
		return Plan{Refusal: &Refusal{Status: 400, Body: map[string]any{
			"ok":      false,
			"error":   "invalid_url",
			"message": "disallowed hostname: " + caller.SelfHost,
			"blocked": map[string]any{
				"reason":       "ssrf",
				"phase":        "target",
				"addressClass": addrClass,
				"retryable":    false,
			},
		}}}
	}
	if callerinput.HasCookies(payload) {
		return Plan{Refusal: &Refusal{Status: 400, Body: callerinput.CookiesRefused(true)}}
	}
	for name, v := range payload {
		if !slices.Contains(notForNodes, name) {
			p.ForNode[name] = v
		}
	}
	if headers, ok := p.ForNode["headers"].(map[string]any); ok {
		rest := map[string]any{}
		for name, v := range headers {
			if !slices.Contains(keyHeaders, strings.ToLower(strings.TrimSpace(name))) {
				rest[name] = v
			}
		}
		p.ForNode["headers"] = rest
	}
	if caller.Path == "/v1/scrape" || caller.Path == "/v1/extract" {
		p.ReadsPages = true
		if refusal := p.takeHubParts(payload, caller); refusal != nil {
			return refuse(refusal.Status, refusal.Code, refusal.Message)
		}
		if urls, ok := payload["urls"].([]any); ok {
			limit := MaxExtractURLs
			if caller.Path == "/v1/scrape" {
				limit = MaxScrapeURLs
			}
			p.PageURLs = urls[:min(len(urls), limit)]
		} else {
			p.PageURLs = []any{payload["url"]}
		}
	}

	p.Site = strings.ToLower(callerinput.Text(payload["site"]))
	if p.Site == "" {
		switch {
		case p.ReadsPages && len(p.PageURLs) > 0:
			commonHost := ""
			for _, raw := range p.PageURLs {
				text, _ := raw.(string)
				u, ok := weburl.Parse(text, "")
				if !ok || u == nil {
					commonHost = ""
					break
				}
				h := canonicalStickyHost(u.Hostname())
				if h == "" {
					commonHost = ""
					break
				}
				if commonHost == "" {
					commonHost = h
				} else if commonHost != h {
					commonHost = ""
					break
				}
			}
			p.StickyHost = commonHost
		case caller.Path == "/v1/catalog" || caller.Path == "/v1/map" || caller.Path == "/v1/crawl":
			if text, ok := payload["url"].(string); ok {
				if u, ok := weburl.Parse(text, ""); ok && u != nil {
					p.StickyHost = canonicalStickyHost(u.Hostname())
				}
			}
		}
	}
	p.NeedsBrowser = needsBrowser(payload)
	p.TakesCached = takesCached(payload)
	p.AllowsSearch = caller.Path == "/v1/jobs" || caller.Path == "/v1/company"
	p.NeedsRobotsBypass = p.ForNode["respectRobots"] == false || p.ForNode["robots"] == false
	ephemeral := payload["ephemeral"] == true
	user := tenant.User(caller.UserID)
	if caller.Path == "/v1/scrape" && caller.HasBucket && !ephemeral {
		p.LargeFilesMaxBytes = artifactset.MaxBytes
		if p.Private || user != "owner" {
			p.LargeFilesOf = user
		}
	}
	p.PrivateScreenshots = p.Private || caller.Path == "/v1/interact"
	p.PrivateFetches = p.Private || ephemeral
	if caller.Path == "/v1/interact" {
		p.NeedsBrowser = true
		p.Principal = strings.TrimSpace(caller.Principal)
		if p.Principal == "" {
			p.Principal = "default"
		}
		if callerinput.Truthy(payload["sessionId"]) {
			m := reSession().FindStringSubmatch(callerinput.Text(payload["sessionId"]))
			if m == nil {
				return refuse(400, "invalid_session_id", "malformed interact sessionId")
			}
			p.Site, p.ForNode["sessionId"], p.KeepsSession = strings.ToLower(m[1]), m[2], true
		}
	}
	mode := strings.ToLower(callerinput.Text(payload["renderMode"]))
	if (caller.Path == "/v1/scrape" || caller.Path == "/v1/extract") && len(p.PageURLs) == 1 && p.Site == "" && !p.NeedsBrowser && (mode == "" || mode == "auto") {
		p.BrowserIfProblem = fleet.NoBrowserProblem
	}
	return p
}

func refuse(status int, code, message string) Plan {
	return Plan{Refusal: &Refusal{Status: status, Body: map[string]any{"ok": false, "error": code, "message": message}}}
}

// takeHubParts takes the collection, the comparison and the language model out of a request to read pages.
func (p *Plan) takeHubParts(payload map[string]any, caller Caller) *callerinput.Refusal {
	delete(p.ForNode, "collectionId")
	delete(p.ForNode, "llm")
	if name := callerinput.Text(payload["collectionId"]); name != "" {
		c, refusal := tenant.ResolveCollection(name, caller.UserID, p.Private)
		if refusal != nil {
			return refusal
		}
		p.CollectionID = c.Key
	}
	if _, hasURLs := payload["urls"].([]any); hasURLs {
		return nil
	}
	formats, _ := payload["formats"].([]any)
	if tracking, rest := pagechange.Asked(formats); tracking != nil {
		p.Changes, p.ForNode["formats"] = tracking, rest
	}
	p.Summary = slices.Contains(formats, any("summary"))
	for _, f := range formats {
		if spec, _ := f.(map[string]any); spec["type"] == "json" {
			prompt := callerinput.Text(spec["prompt"])
			if schema, _ := spec["schema"].(map[string]any); prompt != "" || schema != nil {
				p.JSON = &JSONFormat{Prompt: prompt, Schema: schema}
			}
			break
		}
	}
	return nil
}

// reSession matches `<node>.<ID>`. The node signs its ID for the caller and their client, so only they can use it.
var reSession = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`(?i)^([a-z0-9][a-z0-9_-]{0,31})\.(efi_[0-9a-z.]+)$`)
})

func namesHost(payload map[string]any, host string) bool {
	host = strings.TrimRight(strings.ToLower(host), ".")
	if host == "" {
		return false
	}
	matchesHost := func(raw any) bool {
		text, _ := raw.(string)
		text = strings.TrimSpace(text)
		if text == "" {
			return false
		}
		if u, ok := weburl.Parse(text, ""); ok && strings.TrimRight(strings.ToLower(u.Hostname()), ".") == host {
			return true
		}
		// Handle bare hostnames/domains (e.g., boardUrl, domain, domains[] without scheme).
		if !strings.Contains(text, "://") {
			if u, ok := weburl.Parse("https://"+text, ""); ok && strings.TrimRight(strings.ToLower(u.Hostname()), ".") == host {
				return true
			}
		}
		return false
	}
	candidates := []any{payload["url"], payload["boardUrl"], payload["domain"]}
	if urls, ok := payload["urls"].([]any); ok {
		candidates = append(candidates, urls...)
	}
	if domains, ok := payload["domains"].([]any); ok {
		candidates = append(candidates, domains...)
	}
	if actions, ok := payload["actions"].([]any); ok {
		for _, a := range actions {
			if m, ok := a.(map[string]any); ok && m["url"] != nil {
				candidates = append(candidates, m["url"])
			}
		}
	}
	return slices.ContainsFunc(candidates, matchesHost)
}

func needsBrowser(payload map[string]any) bool {
	mode := strings.ToLower(callerinput.Text(payload["renderMode"]))
	actions, _ := payload["actions"].([]any)
	if mode == "always" || mode == "browser" || payload["mobile"] == true || len(actions) > 0 {
		return true
	}
	formats, _ := payload["formats"].([]any)
	return slices.ContainsFunc(formats, func(f any) bool {
		spec, _ := f.(map[string]any)
		return f == any("screenshot") || spec["type"] == "screenshot"
	})
}

func takesCached(payload map[string]any) bool {
	if payload["urls"] != nil {
		return false
	}
	age := payload["maxAgeMs"]
	if age == nil {
		age = payload["maxAge"]
	}
	ms, ok := callerinput.Number(age)
	return ok && ms > 0 && payload["noCache"] != true
}

// SearchMode is the web search a hub can run for its nodes: "serper" when it has that provider, "any" with another one,
// and "" without any. configured are the names of the settings that are filled in.
func SearchMode(configured []string) string {
	if slices.Contains(configured, "SERPER_API_KEY") {
		return "serper"
	}
	for _, name := range []string{"BRAVE_API_KEY", "TAVILY_API_KEY", "SEARXNG_URL", "CERAMIC_API_KEY", "AI", "SEARCH"} {
		if slices.Contains(configured, name) {
			return "any"
		}
	}
	if slices.Contains(configured, "CLOUDFLARE_ACCOUNT_ID") && slices.Contains(configured, "CLOUDFLARE_WEBSEARCH_API_TOKEN") {
		return "any"
	}
	return ""
}

// NoNode is the answer when no node could take the request.
func (p Plan) NoNode() Refusal {
	body := func(code, message string, retryAfter string) Refusal {
		return Refusal{Status: 503, Body: map[string]any{"ok": false, "error": code, "message": message}, RetryAfter: retryAfter}
	}
	switch {
	case p.KeepsSession:
		return body("session_node_unavailable", "The node that holds this browser session is busy or not connected.", "")
	case p.Site != "":
		return body("no_agents", fmt.Sprintf("The node %q is busy or not connected.", p.Site), "10")
	case p.NeedsBrowser:
		return body("no_agents", "No connected node has a browser right now.", "10")
	}
	return body("no_agents", "No connected node has room for this request right now.", "10")
}

// RefusedPage is a single page refused by an official API preflight.
type RefusedPage struct {
	URL    any            `json:"url"`
	Status int            `json:"status"`
	Body   map[string]any `json:"body"`
}

// ShapeReplyInput holds lightweight metadata from a node's HTTP reply (never large page bodies).
type ShapeReplyInput struct {
	Path             string           `json:"path"`
	SiteID           string           `json:"siteId"`
	HeaderVia        string           `json:"headerVia"`
	BodyVia          string           `json:"bodyVia"`
	SessionID        string           `json:"sessionId"`
	KeepSession      bool             `json:"keepSession"`
	HasFailedResults bool             `json:"hasFailedResults"`
	HasActions       bool             `json:"hasActions,omitempty"`
	BodyURL          string           `json:"bodyUrl,omitempty"`
	FinalURL         string           `json:"finalUrl,omitempty"`
	ReqURL           string           `json:"reqUrl,omitempty"`
	WantsRecords     bool             `json:"wantsRecords,omitempty"`
	FallbackSearch   bool             `json:"fallbackSearch,omitempty"`
	Coverage         string           `json:"coverage,omitempty"`
	Query            string           `json:"query,omitempty"`
	UnverifiedLeads  []map[string]any `json:"unverifiedLeads,omitempty"`
	Company          string           `json:"company,omitempty"`
	Domains          []string         `json:"domains,omitempty"`
	Refused          []RefusedPage    `json:"refused"`
}

// ShapeReplyOutput describes the small field updates the Worker applies to a node reply.
type ShapeReplyOutput struct {
	Via                    string                `json:"via"`
	SetBodyVia             string                `json:"setBodyVia,omitempty"`
	RewriteResultsVia      string                `json:"rewriteResultsVia,omitempty"`
	SetSessionID           string                `json:"setSessionId,omitempty"`
	DeleteSession          bool                  `json:"deleteSession,omitempty"`
	DeleteActionResults    bool                  `json:"deleteActionResults,omitempty"`
	SetURL                 string                `json:"setUrl,omitempty"`
	DeleteRecords          bool                  `json:"deleteRecords,omitempty"`
	SetFallbackSearch      bool                  `json:"setFallbackSearch,omitempty"`
	SetFallbackRan         bool                  `json:"setFallbackRan,omitempty"`
	ReplaceUnverifiedLeads bool                  `json:"replaceUnverifiedLeads,omitempty"`
	UnverifiedLeads        []jobs.UnverifiedLead `json:"unverifiedLeads,omitempty"`
	LeadsDropped           int                   `json:"leadsDropped,omitempty"`
	LeadsDroppedReasons    map[string]int        `json:"leadsDroppedReasons,omitempty"`
	AppendedFailed         []map[string]any      `json:"appendedFailed,omitempty"`
}

// ShapeReply computes caller-facing via, interact sessionId prefixing/stripping, and merged failedResults entries.
func ShapeReply(in ShapeReplyInput) ShapeReplyOutput {
	via := "agent:" + in.SiteID
	if in.HeaderVia != "" && in.HeaderVia != "local-hub" {
		via = in.HeaderVia
	}
	out := ShapeReplyOutput{Via: via}
	if in.BodyVia == "local-hub" {
		out.SetBodyVia = via
	}
	if in.Path == "/v1/scrape" || in.Path == "/v1/extract" {
		out.RewriteResultsVia = via
	}
	if in.Path == "/v1/interact" {
		if in.SessionID != "" && in.KeepSession {
			out.SetSessionID = in.SiteID + "." + in.SessionID
		} else {
			out.DeleteSession = true
		}
		if in.HasActions {
			out.DeleteActionResults = true
		}
		if strings.TrimSpace(in.BodyURL) == "" {
			if u := strings.TrimSpace(in.FinalURL); u != "" {
				out.SetURL = u
			} else if u := strings.TrimSpace(in.ReqURL); u != "" {
				out.SetURL = u
			}
		}
		if !in.WantsRecords {
			out.DeleteRecords = true
		}
	}
	if in.Path == "/v1/jobs" && in.FallbackSearch {
		out.SetFallbackSearch = true
		if in.Coverage == "none" && (strings.TrimSpace(in.Company) != "" || strings.TrimSpace(in.Query) != "" || len(in.Domains) > 0) {
			out.SetFallbackRan = true
		}
	}
	if in.Path == "/v1/jobs" && len(in.UnverifiedLeads) > 0 {
		rep := jobs.CleanUnverifiedLeadMapsReport(in.UnverifiedLeads, in.Company, in.Domains)
		out.ReplaceUnverifiedLeads = true
		out.UnverifiedLeads = rep.Leads
		if rep.Dropped > 0 {
			out.LeadsDropped = rep.Dropped
			out.LeadsDroppedReasons = rep.DroppedReasons
		}
	}
	if (in.HasFailedResults || in.Path == "/v1/scrape") && len(in.Refused) > 0 {
		out.AppendedFailed = make([]map[string]any, 0, len(in.Refused))
		for _, r := range in.Refused {
			out.AppendedFailed = append(out.AppendedFailed, map[string]any{
				"url":       r.URL,
				"status":    r.Status,
				"error":     r.Body["error"],
				"message":   r.Body["message"],
				"retryable": false,
			})
		}
	}
	return out
}

// OfficialAPIFilterInput describes official-API refusals for a scrape/extract request.
type OfficialAPIFilterInput struct {
	PageURLs    []any         `json:"pageUrls"`
	PayloadURLs []any         `json:"payloadUrls"`
	Refused     []RefusedPage `json:"refused"`
	IsPrivate   bool          `json:"isPrivate"`
}

// OfficialAPIFilterOutput decides whether all pages were refused or which remaining URLs go to the node.
type OfficialAPIFilterOutput struct {
	ShortCircuit  bool           `json:"shortCircuit"`
	Status        int            `json:"status,omitempty"`
	Body          map[string]any `json:"body,omitempty"`
	RemainingURLs []any          `json:"remainingUrls,omitempty"`
}

// ResolveOfficialAPIRefusals handles all-refused short-circuiting and partial-refusal URL filtering.
func ResolveOfficialAPIRefusals(in OfficialAPIFilterInput) OfficialAPIFilterOutput {
	if len(in.PageURLs) > 0 && len(in.Refused) == len(in.PageURLs) {
		first := in.Refused[0]
		body := maps.Clone(first.Body)
		if body == nil {
			body = map[string]any{}
		}
		if in.IsPrivate {
			body["visibility"] = "private"
		}
		return OfficialAPIFilterOutput{ShortCircuit: true, Status: first.Status, Body: body}
	}
	if len(in.Refused) == 0 {
		return OfficialAPIFilterOutput{}
	}
	remaining := make([]any, 0, len(in.PayloadURLs))
	for _, u := range in.PayloadURLs {
		us, uok := u.(string)
		skip := false
		for _, r := range in.Refused {
			if rs, rok := r.URL.(string); rok && uok && rs == us {
				skip = true
				break
			}
		}
		if !skip {
			remaining = append(remaining, u)
		}
	}
	return OfficialAPIFilterOutput{RemainingURLs: remaining}
}

// HubPageInput holds lightweight metadata for addHubPart (never raw page markdown).
type HubPageInput struct {
	BodyOK          bool   `json:"bodyOk"`
	HasChanges      bool   `json:"hasChanges"`
	KeepsText       bool   `json:"keepsText"`
	BodyURL         string `json:"bodyUrl"`
	PayloadURL      string `json:"payloadUrl"`
	UserID          string `json:"userId"`
	IsPrivate       bool   `json:"isPrivate"`
	HasCollectionID bool   `json:"hasCollectionId"`
	HasSearch       bool   `json:"hasSearch"`
	Ephemeral       bool   `json:"ephemeral"`
	HasURLsArray    bool   `json:"hasUrlsArray"`
	HasResultsArray bool   `json:"hasResultsArray"`
	ResultsCount    int    `json:"resultsCount"`
	PagesCount      int    `json:"pagesCount"`
	HasFirstPage    bool   `json:"hasFirstPage"`
	SendsHeaders    bool   `json:"sendsHeaders"`
	HasBucket       bool   `json:"hasBucket"`
	URLSHA256       string `json:"urlSha256"`
	PipelineVersion int    `json:"pipelineVersion"`
}

// HubPagePlan holds the decisions, warnings, keys, and summary cap for addHubPart.
type HubPagePlan struct {
	Active               bool   `json:"active"`
	DeleteText           bool   `json:"deleteText"`
	URL                  string `json:"url"`
	ShouldIndex          bool   `json:"shouldIndex"`
	IndexOwner           string `json:"indexOwner"`
	TooLargeWarning      string `json:"tooLargeWarning,omitempty"`
	Comparable           bool   `json:"comparable"`
	LastVersionKey       string `json:"lastVersionKey,omitempty"`
	CutComparisonWarning string `json:"cutComparisonWarning"`
	SummaryMaxChars      int    `json:"summaryMaxChars"`
}

// PlanHubPage computes the hub-side post-processing plan for a node's scrape/extract answer.
func PlanHubPage(in HubPageInput) (HubPagePlan, error) {
	if !in.BodyOK {
		return HubPagePlan{}, nil
	}
	user := tenant.User(in.UserID)
	pageURL := in.BodyURL
	if pageURL == "" {
		pageURL = in.PayloadURL
	}
	kept := !in.Ephemeral
	tooLarge := false
	if in.HasResultsArray {
		tooLarge = in.ResultsCount > in.PagesCount
	} else {
		tooLarge = !in.HasFirstPage
	}
	plan := HubPagePlan{
		Active:               true,
		DeleteText:           in.HasChanges && !in.KeepsText,
		URL:                  pageURL,
		ShouldIndex:          in.HasCollectionID && in.HasSearch && kept,
		Comparable:           kept && !in.SendsHeaders,
		CutComparisonWarning: "Only the start of the page was compared with its previous version.",
		SummaryMaxChars:      SummaryMaxChars,
	}
	if in.IsPrivate {
		plan.IndexOwner = user
	}
	if tooLarge {
		plan.TooLargeWarning = "A page was too large to index, compare with its previous version or send to the language model."
	}
	if in.HasBucket && in.URLSHA256 != "" && in.PipelineVersion > 0 {
		obj := storagekeys.Object{Kind: "derived", Version: in.PipelineVersion, Format: "last-version", SHA256: in.URLSHA256}
		if in.IsPrivate {
			obj.UserID = &user
		}
		key, err := storagekeys.Key(obj)
		if err != nil {
			return HubPagePlan{}, err
		}
		plan.LastVersionKey = key
	}
	return plan, nil
}

// HubLLMJSONOutput holds URL-encoded LLM JSON data and filtered warnings for addHubPart.
type HubLLMJSONOutput struct {
	JSON               any    `json:"json"`
	JSONExtractionMode string `json:"jsonExtractionMode"`
	Warnings           []any  `json:"warnings,omitempty"`
	DeleteWarnings     bool   `json:"deleteWarnings"`
}

// FinishHubLLMJSON encodes record URLs on LLM-extracted JSON and removes obsolete heuristic-extraction warnings.
func FinishHubLLMJSON(data any, warnings []any, hasWarnings bool) HubLLMJSONOutput {
	out := HubLLMJSONOutput{
		JSON:               extract.EncodeRecordURLs(data),
		JSONExtractionMode: "llm",
	}
	if hasWarnings {
		kept := make([]any, 0, len(warnings))
		for _, w := range warnings {
			if strings.HasPrefix(fmt.Sprint(w), "Keyless heuristic schema extraction") {
				continue
			}
			kept = append(kept, w)
		}
		if len(kept) == 0 {
			out.DeleteWarnings = true
		} else {
			out.Warnings = kept
		}
	}
	return out
}

// IndexPageCheck decides whether a page is indexable and returns its hash scope and failure warning text.
type IndexPageCheck struct {
	Indexable     bool   `json:"indexable"`
	Scope         string `json:"scope"`
	FailedWarning string `json:"failedWarning"`
}

// CheckIndexPage checks whether a page should be added to a collection index.
func CheckIndexPage(hasMarkdown bool, contentState, owner string) IndexPageCheck {
	indexable := hasMarkdown && (contentState == "" || classify.IsPage(contentState))
	scope := ""
	if owner != "" {
		scope = owner + ":"
	}
	return IndexPageCheck{
		Indexable:     indexable,
		Scope:         scope,
		FailedWarning: "The page could not be added to the collection.",
	}
}

// IndexPageIDs holds formatted document/page identifiers and fallback title for D1 FTS indexing.
type IndexPageIDs struct {
	DocumentID string `json:"documentId"`
	PageID     string `json:"pageId"`
	Title      string `json:"title"`
}

// FormatIndexPageIDs builds pdoc_/doc_ and pg_ identifiers from WebCrypto SHA-256 hex digests.
func FormatIndexPageIDs(owner, pageURL, title, markdownSHA256, urlSHA256 string) IndexPageIDs {
	docPrefix := "doc_"
	if owner != "" {
		docPrefix = "pdoc_"
	}
	if len(markdownSHA256) > 32 {
		markdownSHA256 = markdownSHA256[:32]
	}
	if len(urlSHA256) > 32 {
		urlSHA256 = urlSHA256[:32]
	}
	if title == "" {
		title = pageURL
	}
	return IndexPageIDs{
		DocumentID: docPrefix + markdownSHA256,
		PageID:     "pg_" + urlSHA256,
		Title:      title,
	}
}

// StoredShot describes a screenshot stored in R2.
type StoredShot struct {
	ArtifactID string `json:"artifactId"`
	MimeType   string `json:"mimeType"`
	Bytes      int    `json:"bytes"`
}

// ScreenshotCheckResult reports whether a base64 or decoded screenshot passes size limits and its MIME type.
type ScreenshotCheckResult struct {
	OK       bool   `json:"ok"`
	MimeType string `json:"mimeType,omitempty"`
}

// CheckScreenshot validates screenshot base64/decoded lengths against inlinebody.MaxContentBytes and sniffs JPEG vs PNG
// from the first 3 decoded bytes (never passing raw screenshot data into WASM).
func CheckScreenshot(base64Len, decodedLen int, magic []int) ScreenshotCheckResult {
	maxB64 := (inlinebody.MaxContentBytes*4+2)/3 + 16
	if base64Len <= 0 || base64Len > maxB64 {
		return ScreenshotCheckResult{OK: false}
	}
	if decodedLen < 0 {
		// Pre-decode base64 length check only.
		return ScreenshotCheckResult{OK: true}
	}
	if decodedLen == 0 || decodedLen > inlinebody.MaxContentBytes {
		return ScreenshotCheckResult{OK: false}
	}
	mime := "image/png"
	if len(magic) >= 3 && magic[0] == 0xff && magic[1] == 0xd8 && magic[2] == 0xff {
		mime = "image/jpeg"
	}
	return ScreenshotCheckResult{OK: true, MimeType: mime}
}

// AttachScreenshots builds the screenshot artifact reference fields to attach to a node response.
// actionScreenshotArtifacts is included only when every action screenshot was stored (all-or-nothing).
func AttachScreenshots(mainShot *StoredShot, expectedActionCount int, actionShots []StoredShot) map[string]any {
	fields := map[string]any{}
	if mainShot != nil {
		fields["screenshotArtifactId"] = mainShot.ArtifactID
		fields["screenshotMimeType"] = mainShot.MimeType
		fields["screenshotBytes"] = mainShot.Bytes
	}
	if expectedActionCount > 0 && len(actionShots) == expectedActionCount {
		fields["actionScreenshotArtifacts"] = actionShots
	}
	return fields
}
