package mcpfed

import (
	"net/url"
	"strings"
	"time"
)

// RemoteMCPTimeout is how long the exchange with a server for one query may take.
const RemoteMCPTimeout = 25 * time.Second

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

// SSEEndpoint finds the address in the `endpoint` event that opens a legacy MCP stream. The last event counts only once
// the stream has ended.
func SSEEndpoint(stream string, hasEnded bool) (address string, found bool) {
	events := strings.Split(strings.ReplaceAll(stream, "\r\n", "\n"), "\n\n")
	if !hasEnded {
		events = events[:len(events)-1]
	}
	for _, event := range events {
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
