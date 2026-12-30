package mcpserver

import (
	"encoding/json"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/bartrumb/edgefetch/v2/docs"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
)

const (
	scopeRead  = "crawl:read"
	scopeFetch = "crawl:fetch"
	scopeMCP   = "mcp:call"
)

const (
	defaultScrapeChars   = 100_000
	maxScrapeChars       = 500_000
	defaultArtifactChars = 64 << 10
	maxArtifactChars     = 256 << 10
)

// tool is what the hub decides about a tool besides its description in docs/mcp-tools.json.
type tool struct {
	scope string
	// orMCP: the mcp:call scope is enough as well.
	orMCP bool
	// readsPages: the tool asks sites for pages, so it takes no session cookies of the caller.
	readsPages bool
	// sites are the addresses that a call without robots.txt names. The owner's list must have every one.
	sites func(args object) []any
	// args are the arguments as the hub runs them. Nil: as they came.
	args func(args map[string]json.RawMessage, call *State) map[string]json.RawMessage
}

var tools = map[string]tool{
	"scrape":            {scope: scopeFetch, readsPages: true, sites: scrapeSites, args: scrapeArgs},
	"extract":           {scope: scopeFetch, readsPages: true, sites: allURLs},
	"map":               {scope: scopeFetch, readsPages: true, sites: theURL},
	"crawl":             {scope: scopeFetch, readsPages: true, sites: crawledURL},
	"interact":          {scope: scopeFetch, readsPages: true},
	"fetch_url":         {scope: scopeFetch, readsPages: true, sites: theURL},
	"fetch_batch":       {scope: scopeFetch, readsPages: true, sites: allURLs},
	"search":            {scope: scopeRead, readsPages: true},
	"jobs":              {scope: scopeFetch, readsPages: true, args: jobsArgs},
	"catalog":           {scope: scopeFetch, readsPages: true},
	"agent":             {scope: scopeFetch, readsPages: true},
	"company":           {scope: scopeFetch, readsPages: true, args: includeMarkdownArgs},
	"salaries":          {scope: scopeFetch, readsPages: true, args: includeMarkdownArgs},
	"list_agents":       {scope: scopeRead},
	"read_artifact":     {scope: scopeRead, args: readArtifactArgs},
	"search_artifact":   {scope: scopeRead, args: searchArtifactArgs},
	"search_collection": {scope: scopeRead, args: searchCollectionArgs},
	"find_extractors":   {scope: scopeRead, args: findExtractorsArgs},
	"discover_mcps":     {scope: scopeRead, args: discoverArgs},
	"query_mcp":         {scope: scopeRead, orMCP: true},
}

// missingScope is the scope that a caller lacks for a tool, or "".
func (t tool) missingScope(scopes []string) string {
	if slices.Contains(scopes, scopeFetch) || slices.Contains(scopes, t.scope) || t.orMCP && slices.Contains(scopes, scopeMCP) {
		return ""
	}
	return t.scope
}

func theURL(args object) []any { return []any{args["url"]} }

func scrapeSites(args object) []any {
	if args["urls"] != nil {
		sites := allURLs(args)
		if args["url"] != nil {
			sites = append([]any{args["url"]}, sites...)
		}
		return sites
	}
	return theURL(args)
}

func allURLs(args object) []any {
	entries, _ := args["urls"].([]any)
	urls := make([]any, len(entries))
	for i, entry := range entries {
		urls[i] = entry
		if options, ok := entry.(map[string]any); ok && options["url"] != nil {
			urls[i] = options["url"]
		}
	}
	return urls
}

// crawledURL is nil for a call about a crawl that already runs: it reads nothing.
func crawledURL(args object) []any {
	if trimmed(args["crawlId"]) != "" {
		return nil
	}
	return theURL(args)
}

// parseRobotsFlag reads a boolean robots/respectRobots argument, tolerating string/numeric coercion from MCP client
// bridges on unschema'd fields ("false", "0", "no", "off", 0 -> false; "true", "1", "yes", "on", 1 -> true).
func parseRobotsFlag(v any) (respect, present, valid bool) {
	switch x := v.(type) {
	case nil:
		return true, false, true
	case bool:
		return x, true, true
	case float64:
		switch x {
		case 0:
			return false, true, true
		case 1:
			return true, true, true
		default:
			return false, true, false
		}
	case string:
		switch strings.ToLower(strings.TrimSpace(x)) {
		case "":
			return true, false, true
		case "false", "0", "no", "off":
			return false, true, true
		case "true", "1", "yes", "on":
			return true, true, true
		default:
			return false, true, false
		}
	default:
		return false, true, false
	}
}

// normalizeRobotsArgs canonicalizes string/numeric respectRobots and robots flags to JSON booleans so downstream
// handlers unmarshaling *bool never fail with bad_json, and rejects malformed non-boolean values cleanly.
func normalizeRobotsArgs(args map[string]json.RawMessage) (map[string]json.RawMessage, object) {
	var out map[string]json.RawMessage
	for _, key := range []string{"respectRobots", "robots"} {
		raw, exists := args[key]
		if !exists {
			continue
		}
		var v any
		_ = json.Unmarshal(raw, &v)
		respect, present, valid := parseRobotsFlag(v)
		if !valid {
			return nil, object{
				"ok":         false,
				"error":      "invalid_input",
				"message":    key + " must be a boolean",
				"retryable":  false,
				"via":        "hub",
				"durationMs": 0,
			}
		}
		if out == nil {
			out = maps.Clone(args)
		}
		if !present {
			delete(out, key)
			continue
		}
		out[key] = rawOf(respect)
	}
	if out == nil {
		return args, nil
	}
	return out, nil
}

// openedSites are the addresses a call wants to read although robots.txt closes them. Nil: it does not ask for that.
func (t tool) openedSites(args object) []any {
	if t.sites == nil {
		return nil
	}
	rr, rrPresent, rrValid := parseRobotsFlag(args["respectRobots"])
	rb, rbPresent, rbValid := parseRobotsFlag(args["robots"])
	disables := (rrPresent && (!rrValid || !rr)) || (rbPresent && (!rbValid || !rb))
	if !disables {
		return nil
	}
	return t.sites(args)
}

func trimmed(v any) string {
	text, _ := v.(string)
	return strings.TrimSpace(text)
}

func rawOf(v any) json.RawMessage { return compact(v) }

// wholeOf is a number argument without its fraction, clamped to 32-bit int range, or 0.
func wholeOf(raw json.RawMessage) int {
	var n float64
	if json.Unmarshal(raw, &n) != nil || math.IsNaN(n) || math.IsInf(n, 0) || math.Abs(n) > 1<<52 {
		return 0
	}
	f := math.Floor(n)
	if f > math.MaxInt32 {
		return math.MaxInt32
	}
	if f < math.MinInt32 {
		return math.MinInt32
	}
	return int(f)
}

func isTrue(raw json.RawMessage) bool { return string(raw) == "true" }

func raws(fields object) map[string]json.RawMessage {
	out := make(map[string]json.RawMessage, len(fields))
	for name, value := range fields {
		out[name] = rawOf(value)
	}
	return out
}

func includeMarkdownArgs(args map[string]json.RawMessage, call *State) map[string]json.RawMessage {
	call.IncludeMarkdown = isTrue(args["includeMarkdown"])
	if args["includeMarkdown"] == nil {
		return args
	}
	out := maps.Clone(args)
	delete(out, "includeMarkdown")
	return out
}

func jobsArgs(args map[string]json.RawMessage, call *State) map[string]json.RawMessage {
	if call != nil {
		call.FallbackSearch = isTrue(args["fallbackSearch"])
	}
	boardURL := strings.TrimSpace(textOf(args["boardUrl"]))
	if boardURL == "" {
		return args
	}
	out := maps.Clone(args)
	delete(out, "boardUrl")
	var urls []string
	if raw := out["urls"]; len(raw) > 0 {
		_ = json.Unmarshal(raw, &urls)
	}
	if !slices.Contains(urls, boardURL) {
		urls = append([]string{boardURL}, urls...)
	}
	out["urls"] = rawOf(urls)
	return out
}

func scrapeArgs(args map[string]json.RawMessage, _ *State) map[string]json.RawMessage {
	chars, _ := extract.ClampMCPInlineChars(wholeOf(args["maxChars"]), defaultScrapeChars, maxScrapeChars, isTrue(args["allowLarge"]))
	name := "maxChars"
	if args["maxChars"] == nil {
		name = "defaultMaxChars"
	}
	out := maps.Clone(args)
	delete(out, "allowLarge")
	out[name] = rawOf(chars)
	return out
}

// lookup is which stored artifact a call means.
func lookup(args map[string]json.RawMessage) object {
	id := strings.TrimSpace(textOf(args["artifactId"]))
	if id == "" {
		id = strings.TrimSpace(textOf(args["blobSha256"]))
	}
	out := object{"blobSha256": strings.ToLower(id)}
	for name, values := range map[string][]string{
		"retention": {"stored", "transient"}, "format": {"markdown", "raw", "image"}, "visibility": {"private", "public"},
	} {
		if value := textOf(args[name]); slices.Contains(values, value) {
			out[name] = value
		}
	}
	return out
}

func readArtifactArgs(args map[string]json.RawMessage, call *State) map[string]json.RawMessage {
	limit, clamped := extract.ClampMCPInlineChars(wholeOf(args["limit"]), defaultArtifactChars, maxArtifactChars, isTrue(args["allowLarge"]))
	out := lookup(args)
	requested := strings.TrimSpace(textOf(args["artifactId"]))
	if requested == "" {
		requested, _ = out["blobSha256"].(string)
	}
	call.ArtifactID = requested
	if clamped {
		call.PagedArtifact = requested
	}
	out["offset"], out["limit"] = max(0, wholeOf(args["offset"])), limit
	return raws(out)
}

func searchArtifactArgs(args map[string]json.RawMessage, call *State) map[string]json.RawMessage {
	out := lookup(args)
	if call != nil {
		echo := object{}
		if id := strings.TrimSpace(textOf(args["artifactId"])); id != "" {
			echo["artifactId"] = id
		} else if id, _ := out["blobSha256"].(string); id != "" {
			echo["artifactId"] = id
		}
		if v := textOf(args["text"]); v != "" {
			echo["text"] = v
		} else if v := textOf(args["pattern"]); v != "" {
			echo["pattern"] = v
		} else if v := textOf(args["filter"]); v != "" {
			echo["filter"] = v
		} else if v := textOf(args["query"]); v != "" {
			echo["text"] = v
		}
		if raw := args["caseSensitive"]; len(raw) > 0 {
			var b bool
			if json.Unmarshal(raw, &b) == nil {
				echo["caseSensitive"] = b
			} else {
				var s string
				if json.Unmarshal(raw, &s) == nil {
					if parsed, err := strconv.ParseBool(strings.TrimSpace(s)); err == nil {
						echo["caseSensitive"] = parsed
					}
				}
			}
		}
		for _, k := range []string{"context", "limit"} {
			if raw := args[k]; len(raw) > 0 {
				var n float64
				if json.Unmarshal(raw, &n) == nil && !math.IsNaN(n) && !math.IsInf(n, 0) {
					echo[k] = wholeOf(raw)
				} else {
					var s string
					if json.Unmarshal(raw, &s) == nil {
						if f, err := strconv.ParseFloat(strings.TrimSpace(s), 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
							echo[k] = int(math.Floor(f))
						}
					}
				}
			}
		}
		for _, k := range []string{"format", "retention"} {
			if v, ok := out[k].(string); ok && v != "" {
				echo[k] = v
			}
		}
		if len(echo) > 0 {
			call.Echo = echo
		}
	}
	out["args"] = args
	return raws(out)
}

func numberOr(raw json.RawMessage, fallback int) int {
	var n *float64
	if json.Unmarshal(raw, &n) != nil || n == nil {
		return fallback
	}
	return wholeOf(raw)
}

func searchCollectionArgs(args map[string]json.RawMessage, call *State) map[string]json.RawMessage {
	id := strings.TrimSpace(textOf(args["collectionId"]))
	if id == "" {
		id = "default"
	}
	out := object{"collectionId": id, "query": textOf(args["query"]), "limit": numberOr(args["limit"], 10)}
	call.Echo = object{"collectionId": id, "query": out["query"]}
	if visibility := textOf(args["visibility"]); visibility == "private" || visibility == "public" {
		out["visibility"] = visibility
		if visibility == "private" {
			call.Echo["visibility"] = visibility
		}
	}
	return raws(out)
}

func findExtractorsArgs(args map[string]json.RawMessage, _ *State) map[string]json.RawMessage {
	out := object{"query": textOf(args["query"]), "limit": numberOr(args["limit"], 10)}
	if category := textOf(args["category"]); category != "" {
		out["category"] = category
	}
	return raws(out)
}

func discoverArgs(args map[string]json.RawMessage, _ *State) map[string]json.RawMessage {
	out := object{"remoteOnly": isTrue(args["remoteOnly"]), "limit": numberOr(args["limit"], 20)}
	if query := textOf(args["query"]); query != "" {
		out["query"] = query
	}
	return raws(out)
}

// listed is a tool of docs/mcp-tools.json, as tools/list serves it.
type listed struct {
	name       string
	definition mcpfed.OrderedObject
	closed     bool // it names every argument it takes
	arguments  []string
}

var listedTools = sync.OnceValue(func() []listed {
	parsed, err := mcpfed.ParseOrderedJSON(docs.MCPTools, 64)
	if err != nil {
		panic("docs/mcp-tools.json: " + err.Error())
	}
	entries := parsed.([]any)
	out := make([]listed, len(entries))
	for i, entry := range entries {
		definition := entry.(mcpfed.OrderedObject)
		name, _ := definition.GetString("name")
		annotations, _ := definition.Get("annotations")
		title, _ := annotations.(mcpfed.OrderedObject).Get("title")
		schema, _ := definition.Get("inputSchema")
		properties, _ := schema.(mcpfed.OrderedObject).Get("properties")
		extra, _ := schema.(mcpfed.OrderedObject).Get("additionalProperties")
		out[i] = listed{name: name, closed: extra == false, definition: append(definition, mcpfed.OrderedEntry{Key: "title", Value: title})}
		for _, property := range properties.(mcpfed.OrderedObject) {
			out[i].arguments = append(out[i].arguments, property.Key)
		}
	}
	return out
})

// ToolNames are the names of all tools, in tools/list order.
func ToolNames() []string {
	names := make([]string, len(listedTools()))
	for i, t := range listedTools() {
		names[i] = t.name
	}
	return names
}

// unknownArguments warns about arguments that a tool does not have, each with the nearest one that it has. The call
// still runs: without the warning a misspelled option is silently ignored. names lists them for the trace.
func (t listed) unknownArguments(args map[string]json.RawMessage) (warning, names string) {
	if !t.closed {
		return "", ""
	}
	var unknown, parts []string
	for name := range args {
		if slices.Contains(t.arguments, name) {
			continue
		}
		if (name == "respectRobots" || name == "robots") && tools[t.name].sites != nil {
			continue
		}
		if t.name == "search_artifact" && (name == "query" || name == "offset") {
			continue
		}
		unknown = append(unknown, name)
	}
	if len(unknown) == 0 {
		return "", ""
	}
	slices.Sort(unknown)
	unknown = unknown[:min(len(unknown), 16)]
	for _, name := range unknown {
		part := strconv.Quote(name)
		if near := t.nearest(name); near != "" {
			part += " (did you mean " + strconv.Quote(near) + "?)"
		}
		parts = append(parts, part)
	}
	plural := "s"
	if len(unknown) == 1 {
		plural = ""
	}
	names = cut(strings.Join(unknown, ","), 256)
	return "Warning: " + t.name + " ignored unknown argument" + plural + " " + strings.Join(parts, ", ") +
		". See the tool's inputSchema for supported arguments.", names
}

func (t listed) nearest(name string) string {
	const longest = 64 // no argument is longer, and the comparison takes the product of both lengths
	if len(name) > longest {
		return ""
	}
	best, distance := "", max(2, len(name)/3)+1
	for _, known := range t.arguments {
		if d := editDistance(strings.ToLower(name), strings.ToLower(known)); d < distance {
			best, distance = known, d
		}
	}
	return best
}

func editDistance(a, b string) int {
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i := 1; i <= len(a); i++ {
		diagonal := row[0]
		row[0] = i
		for j := 1; j <= len(b); j++ {
			up := row[j]
			changed := diagonal
			if a[i-1] != b[j-1] {
				changed++
			}
			row[j] = min(up+1, row[j-1]+1, changed)
			diagonal = up
		}
	}
	return row[len(b)]
}
