package mcpfed

import (
	"math"
	"net/url"
	"strings"
	"time"
)

const (
	// RemoteMCPTimeout is how long the exchange with a server for one query may take.
	RemoteMCPTimeout = 25 * time.Second
	// RemoteMCPTimeoutMs is RemoteMCPTimeout in milliseconds.
	RemoteMCPTimeoutMs int64 = int64(RemoteMCPTimeout / time.Millisecond)
	// MinRemoteMCPTimeoutMs is the lower bound for a caller-requested MCP exchange timeout.
	MinRemoteMCPTimeoutMs int64 = 500
	// MCPProtocolVersion is the MCP protocol version sent by EdgeFetch when talking to remote MCP servers.
	MCPProtocolVersion = "2025-03-26"
)

// ExchangeBudget computes the clamped exchange deadline (epoch ms) and remaining response byte cap.
func ExchangeBudget(nowMs int64, timeoutMs *float64) (deadlineAt int64, remainingBytes int) {
	ms := RemoteMCPTimeoutMs
	if timeoutMs != nil && !math.IsNaN(*timeoutMs) {
		switch {
		case *timeoutMs <= float64(MinRemoteMCPTimeoutMs):
			ms = MinRemoteMCPTimeoutMs
		case *timeoutMs >= float64(RemoteMCPTimeoutMs):
			ms = RemoteMCPTimeoutMs
		default:
			ms = int64(*timeoutMs)
		}
	}
	return nowMs + ms, MaxRemoteMCPResponseBytes
}

// InitializeRPC returns the JSON-RPC 2.0 initialize request payload sent when connecting to a remote MCP server.
func InitializeRPC(hubVersion string) OrderedObject {
	return OrderedObject{
		{Key: "id", Value: "ef-init-1"},
		{Key: "method", Value: "initialize"},
		{Key: "params", Value: OrderedObject{
			{Key: "protocolVersion", Value: MCPProtocolVersion},
			{Key: "capabilities", Value: OrderedObject{}},
			{Key: "clientInfo", Value: OrderedObject{
				{Key: "name", Value: "edgefetch-hub"},
				{Key: "version", Value: hubVersion},
			}},
		}},
	}
}

// ServerHTTPStepInput carries the HTTP status and response headers of one Streamable HTTP MCP round-trip.
type ServerHTTPStepInput struct {
	BaseURL       string `json:"baseUrl"`
	Origin        string `json:"origin"`
	SelfHost      string `json:"selfHost"`
	Status        int    `json:"status"`
	Location      string `json:"location"`
	SessionHeader string `json:"sessionHeader"`
	PrevSessionID string `json:"prevSessionId"`
	Redirects     int    `json:"redirects"`
	HasID         bool   `json:"hasId"`
}

// ServerHTTPStepResult directs the Streamable HTTP transport on what to do next.
type ServerHTTPStepResult struct {
	Action    string           `json:"action"`
	NextURL   string           `json:"nextUrl,omitempty"`
	SessionID string           `json:"sessionId,omitempty"`
	Problem   *ExchangeFailure `json:"problem,omitempty"`
}

// EvaluateServerHTTPStep enforces single same-origin 307/308 redirects, 404/405 legacy SSE fallback, and empty-reply rules.
func EvaluateServerHTTPStep(in ServerHTTPStepInput) ServerHTTPStepResult {
	if in.Status >= 300 && in.Status < 400 {
		if in.Redirects == 0 && (in.Status == 307 || in.Status == 308) {
			if next := ServerAddress(in.BaseURL, in.Location, in.Origin, in.SelfHost); next != "" {
				return ServerHTTPStepResult{Action: "redirect", NextURL: next}
			}
		}
		return ServerHTTPStepResult{Action: "fail", Problem: ExchangeFailed("redirect", in.Status)}
	}
	if (in.Status == 404 || in.Status == 405) && in.Redirects == 0 {
		return ServerHTTPStepResult{Action: "fallback_sse"}
	}
	sessionID := strings.TrimSpace(in.SessionHeader)
	if sessionID == "" {
		sessionID = in.PrevSessionID
	}
	if !in.HasID {
		return ServerHTTPStepResult{Action: "done", SessionID: sessionID}
	}
	if in.Status == 202 || in.Status == 204 {
		return ServerHTTPStepResult{Action: "fail", Problem: ExchangeFailed("no_reply", in.Status), SessionID: sessionID}
	}
	return ServerHTTPStepResult{Action: "read_body", SessionID: sessionID}
}

// ServerAddress resolves an address that a server named, in a redirect or an event stream. It is "" when the address is
// not public https or leaves the server's origin: the credentials must not follow it.
func ServerAddress(base, address, origin, selfHost string) string {
	address = strings.TrimSpace(address)
	from, err := url.Parse(base)
	if err != nil || address == "" {
		return ""
	}
	to, err := from.Parse(address)
	if err != nil {
		return ""
	}
	check := IsSafePublicHTTPSURL(to.String(), selfHost)
	if !check.OK || check.Origin != origin {
		return ""
	}
	return check.Normalized
}

// SSEEndpointStream parses complete SSE events from a streaming buffer for an `endpoint` event and returns how many
// UTF-16 code units were consumed so JS callers can slice their buffer cleanly.
func SSEEndpointStream(raw string, ended bool) (address string, found bool, consumedUTF16 int) {
	whole, consumed := WholeSSEEvents(raw, ended)
	if whole == "" {
		return "", false, consumed
	}
	address, found = SSEEndpoint(whole)
	return address, found, consumed
}

// SSEEndpoint finds the address in the `endpoint` event that opens a legacy MCP stream.
func SSEEndpoint(events string) (address string, found bool) {
	for event := range strings.SplitSeq(strings.ReplaceAll(events, "\r\n", "\n"), "\n\n") {
		name, data := "", []string{}
		for line := range strings.SplitSeq(event, "\n") {
			if value, ok := strings.CutPrefix(line, "event:"); ok {
				name = strings.ToLower(strings.TrimSpace(value))
			} else if value, ok := strings.CutPrefix(line, "data:"); ok {
				data = append(data, strings.TrimLeft(value, " \t"))
			}
		}
		if name == "endpoint" {
			return strings.TrimSpace(strings.Join(data, "\n")), true
		}
	}
	return "", false
}

// ServerToolList is what a server says about itself and its tools.
type ServerToolList struct {
	// Problem is set when there is no list.
	Problem                 *ExchangeFailure      `json:"problem,omitempty"`
	Tools                   []CachedMCPToolSchema `json:"tools"`
	ServerInfo              *ServerInfo           `json:"serverInfo,omitempty"`
	PromptInjectionScrubbed bool                  `json:"promptInjectionScrubbed"`
}

// ServerInfo is the name and version a server gives itself.
type ServerInfo struct {
	Name    string `json:"name,omitempty"`
	Version string `json:"version,omitempty"`
}

// ReadToolList reads the answers to initialize and tools/list. listed is nil when the server was not asked for its tools.
func ReadToolList(initialized, listed OrderedObject, origin string, secret *VaultSecretPayload) ServerToolList {
	clean := func(text string, maxChars int) string {
		return SanitizeConnectorText(text, maxChars, origin, true, secret).Text
	}
	refused := func(rpc OrderedObject, method string) *ExchangeFailure {
		raw, _ := rpc.Get("error")
		if raw == nil {
			return nil
		}
		problem, _ := raw.(OrderedObject)
		message, ok := problem.GetString("message")
		if !ok {
			message = method + " failed"
		}
		return &ExchangeFailure{502, "remote_mcp_rpc_error", clean(message, 240)}
	}
	if problem := refused(initialized, "initialize"); problem != nil {
		return ServerToolList{Problem: problem}
	}
	if problem := refused(listed, "tools/list"); problem != nil {
		return ServerToolList{Problem: problem}
	}

	result, _ := listed.GetObject("result")
	sent, _ := result.Get("tools")
	raw, err := MarshalUnescapedJSON(sent)
	if err != nil {
		raw = []byte("null")
	}
	defs := SanitizeRemoteMCPToolDefsForOrigin(raw, origin)
	if defs.OversizedRejected {
		return ServerToolList{Problem: &ExchangeFailure{502, "remote_mcp_schema_too_large", "The tools/list answer of the server is too large"}}
	}
	out := ServerToolList{Tools: defs.Tools, PromptInjectionScrubbed: defs.PromptInjectionScrubbed}
	about, _ := initialized.GetObject("result")
	about, _ = about.GetObject("serverInfo")
	name, _ := about.GetString("name")
	version, _ := about.GetString("version")
	if info := (ServerInfo{clean(name, 120), clean(version, 48)}); info != (ServerInfo{}) {
		out.ServerInfo = &info
	}
	return out
}
