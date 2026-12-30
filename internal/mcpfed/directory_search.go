package mcpfed

import (
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/callerinput"
)

const (
	// GlamaSource is the one directory that needs an API key; it is skipped without one.
	GlamaSource = "glama"
	// RegistryCacheTTLMs is the cache lifetime when every enabled MCP directory answered.
	RegistryCacheTTLMs = 5 * 60_000
	// RegistryPartialCacheTTLMs is the shorter cache lifetime when one or more directories failed.
	RegistryPartialCacheTTLMs = 15_000
)

// glamaAttribution is required by the Glama API Data License wherever Glama records are displayed.
const glamaAttribution = "MCP server data from Glama (https://glama.ai/mcp/servers). Each Glama record links to its Glama listing."

// directory is one public list of MCP servers.
type directory struct {
	source string
	label  string
	// pages are tried in order until one answers.
	pages []directoryPage
	parse func(body, selfHost string) ([]NormalizedMCPRegistryEntry, error)
	// looseSearch marks a directory that also returns servers unrelated to the query.
	looseSearch bool
}

type directoryPage struct {
	url, queryParam, limitParam string
	extraParams                 map[string]string
	// alwaysQuery sends the query parameter even when the query is empty.
	alwaysQuery bool
	html        bool
}

func jsonDirectory(parse func(json.RawMessage, string) ([]NormalizedMCPRegistryEntry, error)) func(string, string) ([]NormalizedMCPRegistryEntry, error) {
	return func(body, selfHost string) ([]NormalizedMCPRegistryEntry, error) {
		return parse(json.RawMessage(body), selfHost)
	}
}

// directories are the searched lists. Servers found in several keep the details of the first, so order matters.
var directories = []directory{
	{
		source: "officialRegistry", label: "Official MCP Registry",
		pages: []directoryPage{{
			url:         OfficialMCPRegistryURL,
			queryParam:  "search",
			limitParam:  "limit",
			extraParams: map[string]string{"version": "latest"},
		}},
		parse: jsonDirectory(ParseOfficialRegistryPayload),
	},
	{
		source: GlamaSource, label: "Glama MCP Directory",
		pages: []directoryPage{{url: GlamaMCPRegistryURL, queryParam: "query", limitParam: "first", alwaysQuery: true}},
		parse: jsonDirectory(ParseGlamaRegistryPayload),
	},
	{
		source: "smithery", label: "Smithery MCP Directory",
		// Smithery answers HTTP 500 to `?q=`.
		pages:       []directoryPage{{url: SmitheryMCPRegistryURL, queryParam: "search", limitParam: "pageSize"}},
		parse:       jsonDirectory(ParseSmitheryRegistryPayload),
		looseSearch: true,
	},
	{
		source: "pulsemcp", label: "PulseMCP Directory",
		pages: []directoryPage{
			{url: PulseMCPWebDirectoryURL, queryParam: "q", html: true},
		},
		parse: ParsePulseMCPRegistryPayload,
	},
}

// DirectorySearch is one search of the public MCP server directories. The caller does the requests of Requests, gives
// each body to ReadAnswer, and passes all answers to Merge.
type DirectorySearch struct {
	Query       string `json:"query"`
	RemoteOnly  bool   `json:"remoteOnly"`
	Limit       int    `json:"limit"`
	SelfHost    string `json:"selfHost"`
	HasGlamaKey bool   `json:"hasGlamaKey"`
}

// DirectoryRequest asks one directory. URLs are tried in order until one gives an answer ReadAnswer accepts.
type DirectoryRequest struct {
	Source  string            `json:"source"`
	URLs    []string          `json:"urls"`
	Headers map[string]string `json:"headers"`
}

// DirectoryAnswer is what came of a request: the servers, or the HTTP status or error it failed with.
type DirectoryAnswer struct {
	Source  string                       `json:"source"`
	Entries []NormalizedMCPRegistryEntry `json:"entries,omitempty"`
	Status  int                          `json:"status,omitempty"`
	Error   string                       `json:"error,omitempty"`
}

// DirectoryResult is the reply to a directory search.
type DirectoryResult struct {
	OK         bool                         `json:"ok"`
	Status     int                          `json:"status"`
	Query      string                       `json:"query"`
	RemoteOnly bool                         `json:"remoteOnly"`
	Partial    bool                         `json:"partial"`
	Cached     bool                         `json:"cached"`
	Count      int                          `json:"count"`
	Servers    []NormalizedMCPRegistryEntry `json:"servers"`
	// VendorCatalog and Catalog are the same list: callers read either name.
	VendorCatalog []VendorDirectoryEntry `json:"vendorCatalog,omitempty"`
	Catalog       []VendorDirectoryEntry `json:"catalog,omitempty"`
	CatalogCount  int                    `json:"catalogCount"`
	SourceStatus  map[string]string      `json:"sourceStatus"`
	Attribution   string                 `json:"attribution,omitempty"`
	Warnings      []string               `json:"warnings,omitempty"`
	Error         string                 `json:"error,omitempty"`
}

// Normalized returns the search with its query cleaned, host lowercased, and limit in range.
func (s DirectorySearch) Normalized() DirectorySearch {
	s.Query = SanitizeManifestString(s.Query, 120)
	s.SelfHost = strings.ToLower(strings.TrimSpace(s.SelfHost))
	if s.Limit <= 0 {
		s.Limit = 20
	}
	s.Limit = min(max(s.Limit, 1), 100)
	return s
}

// ReadDirectoryQuery parses raw HTTP/tool directory query inputs into a normalized DirectorySearch.
func ReadDirectoryQuery(q, query *string, remoteOnly, limit any, selfHost string, hasGlamaKey bool) DirectorySearch {
	rawQuery := ""
	if q != nil {
		rawQuery = *q
	} else if query != nil {
		rawQuery = *query
	}
	remote := remoteOnly == true || remoteOnly == "true" || remoteOnly == "1"
	lim := 0
	if limit != nil {
		lim = callerinput.Int(limit, 0, 1, 100)
	}
	return DirectorySearch{
		Query:       rawQuery,
		RemoteOnly:  remote,
		Limit:       lim,
		SelfHost:    selfHost,
		HasGlamaKey: hasGlamaKey,
	}.Normalized()
}

// CacheKey returns the canonical cache key for a normalized directory search.
func (s DirectorySearch) CacheKey() string {
	s = s.Normalized()
	keyObj := s
	keyObj.Query = strings.ToLower(s.Query)
	raw, _ := json.Marshal(keyObj)
	return string(raw)
}

// upstreamLimit asks for more when entries without a remote endpoint will be dropped.
func (s DirectorySearch) upstreamLimit() int {
	if s.RemoteOnly {
		return min(s.Limit*2, 100)
	}
	return s.Limit
}

func (s DirectorySearch) skips(d directory) bool { return d.source == GlamaSource && !s.HasGlamaKey }

// Requests lists the requests to make. Glama's also needs the key as a bearer token.
func (s DirectorySearch) Requests() []DirectoryRequest {
	s = s.Normalized()
	requests := make([]DirectoryRequest, 0, len(directories))
	for _, d := range directories {
		if s.skips(d) {
			continue
		}
		accept := "application/json"
		urls := make([]string, 0, len(d.pages))
		for _, page := range d.pages {
			query := url.Values{}
			if s.Query != "" || page.alwaysQuery {
				query.Set(page.queryParam, s.Query)
			}
			if page.limitParam != "" {
				query.Set(page.limitParam, strconv.Itoa(s.upstreamLimit()))
			}
			for k, v := range page.extraParams {
				query.Set(k, v)
			}
			address := page.url
			if len(query) > 0 {
				address += "?" + query.Encode()
			}
			urls = append(urls, address)
			if page.html {
				accept = "text/html, application/json;q=0.9"
			}
		}
		requests = append(requests, DirectoryRequest{
			Source: d.source, URLs: urls,
			Headers: map[string]string{"accept": accept, "user-agent": "EdgeFetch (bot@edgefetch.dev)"},
		})
	}
	return requests
}

// ReadAnswer reads the servers out of a directory's reply.
func (s DirectorySearch) ReadAnswer(source, body string) ([]NormalizedMCPRegistryEntry, error) {
	s = s.Normalized()
	i := slices.IndexFunc(directories, func(d directory) bool { return d.source == source })
	if i < 0 {
		return nil, fmt.Errorf("unknown directory %q", source)
	}
	d := directories[i]
	trimmed := strings.TrimSpace(body)
	if trimmed == "" {
		return nil, fmt.Errorf("empty response body from %s", d.label)
	}
	expectsHTML := slices.ContainsFunc(d.pages, func(p directoryPage) bool { return p.html })
	if !expectsHTML && looksLikeHTMLOrChallenge(trimmed) {
		return nil, fmt.Errorf("unexpected HTML or challenge response from %s", d.label)
	}
	if isWAFChallengeBody(trimmed) {
		return nil, fmt.Errorf("challenge response from %s", d.label)
	}
	entries, err := d.parse(body, s.SelfHost)
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 && isSoftBlockedHTMLBody(trimmed) {
		return nil, fmt.Errorf("blocked HTML response from %s", d.label)
	}
	if d.looseSearch {
		entries = s.onlyMatching(entries)
	}
	return entries, nil
}

func looksLikeHTMLOrChallenge(trimmed string) bool {
	if trimmed == "" {
		return false
	}
	if trimmed[0] == '<' {
		return true
	}
	return isWAFChallengeBody(trimmed)
}

func isWAFChallengeBody(trimmed string) bool {
	low := strings.ToLower(trimmed)
	for _, marker := range []string{
		"cdn-cgi/challenge-platform",
		"cf-browser-verification",
		"cf_chl_opt",
		"attention required! | cloudflare",
		"checking your browser before accessing",
		"enable javascript and cookies to continue",
		"verify you are human",
		"<title>just a moment",
		"ddos-guard",
		"px-captcha",
		"_incapsula_resource",
	} {
		if strings.Contains(low, marker) {
			return true
		}
	}
	return false
}

func isSoftBlockedHTMLBody(trimmed string) bool {
	low := strings.ToLower(trimmed)
	if !strings.Contains(low, "<html") && !strings.Contains(low, "<!doctype html") && !strings.Contains(low, "<title") {
		return false
	}
	for _, marker := range []string{
		"<title>access denied",
		"<title>403 forbidden",
		"<title>429 too many requests",
		"<title>rate limit",
		"request blocked",
		"sorry, you have been blocked",
	} {
		if strings.Contains(low, marker) {
			return true
		}
	}
	return false
}

// onlyMatching drops servers that do not mention the query. A short list that matches nowhere is kept: the directory
// found those servers by something it does not show.
func (s DirectorySearch) onlyMatching(entries []NormalizedMCPRegistryEntry) []NormalizedMCPRegistryEntry {
	if s.Query == "" || len(entries) <= 5 {
		return entries
	}
	needle := strings.ToLower(s.Query)
	matched := make([]NormalizedMCPRegistryEntry, 0, len(entries))
	for _, e := range entries {
		if strings.Contains(strings.ToLower(e.Name+"\n"+e.Title+"\n"+e.Description), needle) {
			matched = append(matched, e)
		}
	}
	if len(matched) == 0 && len(entries) < s.upstreamLimit() {
		return entries
	}
	return matched
}

// Merge combines the answers into one reply. It fails only when every directory did.
func (s DirectorySearch) Merge(answers []DirectoryAnswer) DirectoryResult {
	s = s.Normalized()
	out := DirectoryResult{
		Status: 502, Query: s.Query, RemoteOnly: s.RemoteOnly,
		Servers: []NormalizedMCPRegistryEntry{}, SourceStatus: map[string]string{},
	}
	found := make([][]NormalizedMCPRegistryEntry, len(directories))
	for i, d := range directories {
		if s.skips(d) {
			out.SourceStatus[d.source] = "disabled"
			continue
		}
		answer := DirectoryAnswer{Error: "no answer"}
		if at := slices.IndexFunc(answers, func(a DirectoryAnswer) bool { return a.Source == d.source }); at >= 0 {
			answer = answers[at]
		}
		if problem := answer.problem(); problem != "" {
			out.SourceStatus[d.source] = "error"
			out.Partial = true
			out.Warnings = append(out.Warnings, d.label+" unavailable: "+problem)
			continue
		}
		out.SourceStatus[d.source] = "ok"
		out.OK = true
		found[i] = answer.Entries
	}
	if !out.OK {
		out.Partial = false
		out.Error = "registry_unavailable"
		return out
	}
	out.Status = 200

	for _, e := range PrependFirstPartyPresets(FuseRegistryEntries(found[0], found[1], found[2], found[3]), s.Query) {
		if s.RemoteOnly && !e.HasRemote {
			continue
		}
		if len(out.Servers) == s.Limit {
			break
		}
		e.Name = cleanDirectoryText(e.Name, 160)
		e.Description = cleanDirectoryText(e.Description, 600)
		if e.Title = cleanDirectoryText(e.Title, 140); e.Title == "" {
			e.Title = e.Name
		}
		if slices.Contains(e.Sources, GlamaSource) {
			out.Attribution = glamaAttribution
		}
		out.Servers = append(out.Servers, e)
	}
	out.Count = len(out.Servers)
	out.VendorCatalog = SearchVendorDirectory(s.Query, s.Limit)
	out.Catalog = out.VendorCatalog
	out.CatalogCount = len(out.VendorCatalog)
	return out
}

func (a DirectoryAnswer) problem() string {
	switch {
	case a.Error != "":
		return a.Error
	case a.Source == GlamaSource && (a.Status == 401 || a.Status == 403):
		return fmt.Sprintf("HTTP %d (GLAMA_API_KEY was rejected; check or rotate it)", a.Status)
	case a.Status >= 300 && a.Status < 400:
		return fmt.Sprintf("Unexpected HTTP %d redirect from registry", a.Status)
	case a.Status != 0 && (a.Status < 200 || a.Status >= 300):
		return fmt.Sprintf("HTTP %d", a.Status)
	}
	return ""
}

// cleanDirectoryText makes text a directory returned safe to show to a model.
func cleanDirectoryText(raw string, maxChars int) string {
	return NeutralizeUntrustedMCPBoundaryTags(SanitizeRemoteMCPText(StripMCPSmugglingChars(raw), maxChars).Text)
}
