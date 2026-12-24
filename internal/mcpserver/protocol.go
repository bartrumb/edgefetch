// Package mcpserver is the hub's MCP server without its transport. It decides what a request gets: the protocol
// version, the checks on headers, the JSON-RPC errors, who may call a tool and how the answer of a tool reads. A hub
// hands it a request, runs the tools it asks for and sends what it returns.
package mcpserver

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"slices"
	"strings"
	"unicode/utf8"
)

// MaxBodyBytes is the largest request that a hub reads.
const MaxBodyBytes = 256 << 10

// MethodPolicy describes how the MCP HTTP endpoint answers a given HTTP method.
type MethodPolicy struct {
	Post   bool   `json:"post,omitempty"`
	Status int    `json:"status,omitempty"`
	Allow  string `json:"allow,omitempty"`
	Error  string `json:"error,omitempty"`
}

// AuthRefusalText holds the error code and user-facing message for an MCP authentication or scope refusal.
type AuthRefusalText struct {
	Error   string `json:"error"`
	Message string `json:"message"`
}

// HTTPConfig is the single source of truth for the MCP Streamable HTTP transport policy shared by both hubs.
type HTTPConfig struct {
	MaxBodyBytes         int                        `json:"maxBodyBytes"`
	CORSAllowMethods     string                     `json:"corsAllowMethods"`
	CORSAllowHeaders     string                     `json:"corsAllowHeaders"`
	CORSExposeHeaders    string                     `json:"corsExposeHeaders"`
	CORSVary             string                     `json:"corsVary"`
	ForbiddenOriginError string                     `json:"forbiddenOriginError"`
	DefaultUserAgent     string                     `json:"defaultUserAgent"`
	AuthRefusals         map[string]AuthRefusalText `json:"authRefusals"`
	Methods              map[string]MethodPolicy    `json:"methods"`
	DefaultMethod        MethodPolicy               `json:"defaultMethod"`
}

// HTTPPolicy returns the authoritative HTTP transport policy for the MCP endpoint.
func HTTPPolicy() HTTPConfig {
	return HTTPConfig{
		MaxBodyBytes:         MaxBodyBytes,
		CORSAllowMethods:     "GET, POST, DELETE, OPTIONS",
		CORSAllowHeaders:     "authorization, x-api-key, content-type, accept, mcp-protocol-version, mcp-method, mcp-name, mcp-session-id, traceparent",
		CORSExposeHeaders:    "www-authenticate, mcp-protocol-version, mcp-session-id, x-trace-id, traceparent",
		CORSVary:             "Origin",
		ForbiddenOriginError: "forbidden_origin",
		DefaultUserAgent:     "mcp-client",
		AuthRefusals: map[string]AuthRefusalText{
			"insufficient_scope": {Error: "insufficient_scope", Message: "This caller key does not have the mcp scope"},
			"unauthorized":       {Error: "unauthorized", Message: "OAuth 2.1 or Bearer token required"},
		},
		Methods: map[string]MethodPolicy{
			"DELETE": {Status: 204},
			"GET":    {Status: 405, Allow: "POST, DELETE, OPTIONS"},
			"POST":   {Post: true},
		},
		DefaultMethod: MethodPolicy{Status: 405, Error: "method_not_allowed"},
	}
}

const (
	modernVersion    = "2026-07-28"
	defaultVersion   = "2025-03-26" // what a request without a version header speaks
	maxBatch         = 20
	listMaxAgeMs     = 300_000
	discoverMaxAgeMs = 60_000
)

// The first version whose serverInfo has icons. Versions are dates, so they compare as strings.
const iconsSince = "2025-11-25"

// supportedVersions lists the newest first.
var supportedVersions = []string{modernVersion, "2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}

// legacyVersions start with an initialize request.
var legacyVersions = supportedVersions[1:]

const (
	codeParse          = -32700
	codeInvalidRequest = -32600
	codeNoMethod       = -32601
	codeInvalidParams  = -32602
	codeInternal       = -32603
	codeScope          = -32001
	codePolicy         = -32003
	codeHeader         = -32020
	codeVersion        = -32022
)

const (
	metaVersion      = "io.modelcontextprotocol/protocolVersion"
	metaServerInfo   = "io.modelcontextprotocol/serverInfo"
	metaSubscription = "io.modelcontextprotocol/subscriptionId"
)

const instructions = `Choose the right tool for the task: (1) Use scrape to read 1 URL (url) or 1 to 15 URLs in one call (urls) — web pages, articles, documentation, PDFs, or RSS/Atom feeds — as clean Markdown with metadata (cached:true with revalidated:true and originStatus:304 means the origin confirmed the cached copy is still current). (2) Use extract to retrieve query-ranked passages across 1 to 20 URLs at once. (3) Use search for open-web, news (topic="news"), and indexed collection discovery. (4) Use interact when a page requires live browser actions (click, fill, press, scroll, screenshots, or video transcripts). (5) Use fetch_url or fetch_batch ONLY for raw unparsed HTTP bytes and response headers on JSON/XML APIs or raw text files — never for HTML articles or web pages. (6) Use map to list a site's URLs, crawl for multi-page site indexing (limit<=5 waits inline unless async:true; default 25 queues), search_collection to query saved collections, read_artifact to page through large stored outputs (returns ok, artifactId, text, offset, nextOffset, hasMore, totalChars), search_artifact to find text, regex matches or JSON records inside one without paging it, jobs for structured job-board search and verification, company for unified company profiles (website, jobs, Wikidata, SEC EDGAR, GitHub, optional places), salaries for deduplicated salary percentiles across job boards (null stats when matched:0, plus parsed normalization metadata), catalog for full Shopify/WooCommerce product catalogs, find_extractors to look up built-in site/API adapters, agent for multi-step LLM-guided research and semantic JSON-Schema extraction (returns markdown for free-text runs or data for schema runs, and reports usedAdapters separately from candidateAdapters), discover_mcps / query_mcp for federated MCP servers, and list_agents for crawler node health. Error rule: transport, DNS, HTTP, auth, and policy failures return ok:false (with retryable); valid queries with zero matches return ok:true with typed empty indicators (coverage:"none", matched:0, matches:[]).`

type object = map[string]any

// Headers are the headers of a request that count. A missing one is nil.
type Headers struct {
	Version   *string `json:"version"`
	Method    *string `json:"method"`
	Name      *string `json:"name"`
	HasCookie bool    `json:"hasCookie"`
}

// message is one JSON-RPC message. A value of the wrong type reads as missing.
type message struct {
	valid  bool
	id     json.RawMessage // nil for a notification
	method string
	params map[string]json.RawMessage
}

func readMessage(raw json.RawMessage) message {
	fields := fieldsOf(raw)
	m := message{id: fields["id"], method: textOf(fields["method"]), params: fieldsOf(fields["params"])}
	var method any
	_ = json.Unmarshal(fields["method"], &method)
	_, named := method.(string)
	m.valid = textOf(fields["jsonrpc"]) == "2.0" && named
	return m
}

func (m message) isNotification() bool {
	return m.id == nil || strings.HasPrefix(m.method, "notifications/")
}

func fieldsOf(raw json.RawMessage) map[string]json.RawMessage {
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(raw, &fields)
	return fields
}

func textOf(raw json.RawMessage) string {
	var text string
	_ = json.Unmarshal(raw, &text)
	return text
}

func errorReply(id json.RawMessage, code int, text string, data object) object {
	failure := object{"code": code, "message": text}
	if data != nil {
		failure["data"] = data
	}
	return object{"jsonrpc": "2.0", "id": id, "error": failure}
}

func resultReply(id json.RawMessage, result object) object {
	return object{"jsonrpc": "2.0", "id": id, "result": result}
}

// negotiated is the version a message is answered in, or the error that refuses it.
type negotiated struct {
	version string
	problem object
}

func (n negotiated) modern() bool { return n.version == modernVersion }

// negotiate picks the version for a single message. A message that names its version in `_meta`, or in the header a
// version without initialize, must repeat its method and name in the headers, and they must agree.
func negotiate(h Headers, m message) negotiated {
	inBody := textOf(fieldsOf(m.params["_meta"])[metaVersion])
	inHeader := valueOf(h.Version)
	legacyHeader := slices.Contains(legacyVersions, inHeader)
	if inBody == "" && m.method != "server/discover" && (h.Version == nil || legacyHeader || m.method == "initialize") {
		if legacyHeader {
			return negotiated{version: inHeader}
		}
		return negotiated{version: defaultVersion}
	}
	mismatch := func(text string) negotiated {
		return negotiated{problem: errorReply(m.id, codeHeader, "Header mismatch: "+text, nil)}
	}
	if inBody == "" && h.Version == nil {
		return negotiated{version: modernVersion} // a client that asks what this server speaks
	}
	if inHeader == "" || inBody != "" && inHeader != inBody {
		return mismatch("MCP-Protocol-Version header must be present and match _meta protocolVersion")
	}
	if !slices.Contains(supportedVersions, inHeader) {
		return negotiated{problem: unsupported(m.id, inHeader)}
	}
	if inHeader != modernVersion {
		return negotiated{version: inHeader}
	}
	if h.Method == nil || *h.Method != m.method {
		return mismatch("Mcp-Method header must match body method '" + m.method + "'")
	}
	named := ""
	switch m.method {
	case "tools/call", "prompts/get":
		named = "name"
	case "resources/read":
		named = "uri"
	}
	if named != "" {
		if valueOf(h.Name) == "" {
			return mismatch("Mcp-Name header is required for " + m.method)
		}
		if name, ok := decodeHeader(*h.Name); !ok || name != textOf(m.params[named]) {
			return mismatch("Mcp-Name header does not match params." + named)
		}
	}
	return negotiated{version: modernVersion}
}

func unsupported(id json.RawMessage, version string) object {
	return errorReply(id, codeVersion, "Unsupported protocol version", object{"supported": supportedVersions, "requested": version})
}

func valueOf(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// decodeHeader reads a header value. One that is not plain ASCII comes as `=?base64?...?=`.
func decodeHeader(raw string) (string, bool) {
	if strings.ContainsFunc(raw, func(r rune) bool { return r != '\t' && (r < 0x20 || r > 0x7e) }) {
		return "", false
	}
	encoded, ok := strings.CutPrefix(raw, "=?base64?")
	if !ok || !strings.HasSuffix(encoded, "?=") {
		return raw, true
	}
	encoded = strings.TrimRight(strings.TrimSuffix(encoded, "?="), "=")
	text, err := base64.RawStdEncoding.DecodeString(encoded)
	return string(text), err == nil && utf8.Valid(text)
}

// initializeVersion answers the version a client asks for in initialize: that one, or the newest that has initialize.
func initializeVersion(asked string) string {
	switch {
	case asked == "":
		return defaultVersion
	case slices.Contains(legacyVersions, asked):
		return asked
	}
	return legacyVersions[0]
}

// BodyProblem answers a request whose body is too large, or could not be read.
func BodyProblem(tooLarge bool) (status int, reply map[string]any) {
	if tooLarge {
		return 413, errorReply(nil, codeInvalidRequest, "MCP payload exceeds 256 KiB", nil)
	}
	return 400, errorReply(nil, codeParse, "Parse error", nil)
}

// IsRootRequest reports whether a request to the root of the site is meant for the MCP server. Clients that were given
// the bare address find the sign-in there and then send every call to the root; refusing those made them refresh their
// tokens in a loop. Pages that a browser asks for are not meant.
func IsRootRequest(method, contentType, accept string, hasSession bool) bool {
	switch method {
	case "POST":
		kind, _, _ := strings.Cut(contentType, ";")
		return strings.EqualFold(strings.TrimSpace(kind), "application/json")
	case "GET":
		accept = strings.ToLower(accept)
		return strings.Contains(accept, "text/event-stream") && !strings.Contains(accept, "text/html")
	case "DELETE":
		return hasSession
	}
	return false
}

// EventStream is a reply of several messages as server-sent events.
func EventStream(messages []map[string]any) string {
	var out strings.Builder
	for _, m := range messages {
		out.WriteString("event: message\ndata: ")
		out.Write(compact(m))
		out.WriteString("\n\n")
	}
	return out.String()
}

// JSON is v without the escapes for HTML, which an MCP client would count against the size of a reply.
func JSON(v any) []byte { return compact(v) }

func compact(v any) []byte {
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	return bytes.TrimSuffix(out.Bytes(), []byte("\n"))
}

func indented(v any) string {
	var out bytes.Buffer
	_ = json.Indent(&out, compact(v), "", "  ")
	return out.String()
}
